package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var githubSlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)
var githubRemoteName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$`)

func validGithubRepo(repo string) bool {
	return githubSlug.MatchString(repo) && !strings.HasSuffix(repo, "/.") && !strings.HasSuffix(repo, "/..")
}

// Read the local config only. Git resolves commondir for linked worktrees.
// Never return a raw remote URL (it may contain embedded credentials).
func githubRemotes(ctx context.Context, root string) map[string]string {
	remotes := map[string]string{}
	raw, err := branchGit(ctx, root, "config", "--local", "--no-includes", "-z", "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		return remotes
	}
	for _, line := range strings.Split(raw, "\x00") {
		k, remote, ok := strings.Cut(line, "\n")
		name := strings.TrimSuffix(strings.TrimPrefix(k, "remote."), ".url")
		if !ok || !githubRemoteName.MatchString(name) {
			continue
		}
		if strings.HasPrefix(remote, "git@github.com:") {
			remote = "ssh://git@github.com/" + strings.TrimPrefix(remote, "git@github.com:")
		}
		u, err := url.Parse(remote)
		if err != nil || !strings.EqualFold(u.Hostname(), "github.com") || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git") {
			continue
		}
		repo := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), ".git")
		if validGithubRepo(repo) {
			remotes[name] = repo
		}
	}
	return remotes
}

func (s *Server) githubProject(id string) *Project {
	for _, p := range s.projectsSnapshot() {
		if p.ID == id {
			return p
		}
	}
	return nil
}

type githubRepo struct {
	ID   int64  `json:"id"`
	Name string `json:"full_name"`
}

func (g githubSession) repository(ctx context.Context, path string, id int64, ttl time.Duration) (githubRepo, string) {
	var repo githubRepo
	res, code := g.get(ctx, path, ttl)
	if code != "" {
		return repo, code
	}
	if json.Unmarshal(res.data, &repo) != nil || repo.ID <= 0 || !validGithubRepo(repo.Name) {
		return repo, "github_response"
	}
	if id != 0 && id != repo.ID {
		return repo, "repo_id_mismatch"
	}
	return repo, ""
}

func (s *Server) githubBound(ctx context.Context, p *Project) (githubSession, string, string) {
	if p.GitHubRepoID == 0 || !validGithubRepo(p.GitHubRepo) {
		return githubSession{}, "", "repo_unbound"
	}
	g, code := s.githubSession()
	if code != "" {
		return g, "", code
	}
	repo, code := g.repository(ctx, "/repos/"+p.GitHubRepo, p.GitHubRepoID, githubDetailTTL)
	if code != "" {
		return g, "", code
	}
	if !strings.EqualFold(repo.Name, p.GitHubRepo) {
		return g, "", "repo_renamed"
	}
	return g, "/repos/" + repo.Name, ""
}

func (s *Server) githubBind(w http.ResponseWriter, r *http.Request) {
	p := s.githubProject(r.PathValue("id"))
	if p == nil {
		githubError(w, "project_not_found")
		return
	}
	var req struct {
		Action string `json:"action"`
		Repo   string `json:"repo"`
		Remote string `json:"remote"`
	}
	if !githubDecode(r, &req) {
		githubError(w, "invalid_request")
		return
	}
	var repo githubRepo
	if req.Action != "unbind" {
		var path string
		switch req.Action {
		case "refresh":
			if p.GitHubRepoID == 0 {
				githubError(w, "repo_unbound")
				return
			}
			path = "/repositories/" + strconv.FormatInt(p.GitHubRepoID, 10)
			req.Remote = p.GitHubRemote
		case "bind", "":
			if req.Repo == "" {
				if req.Remote == "" {
					req.Remote = "origin"
				}
				if !githubRemoteName.MatchString(req.Remote) {
					githubError(w, "invalid_request")
					return
				}
				state, code := s.projectGit(r.Context(), p, "inspect", branchChange{})
				if code != "" {
					githubError(w, code)
					return
				}
				req.Repo = state.Remotes[req.Remote]
				if req.Repo == "" {
					githubError(w, "remote_not_found")
					return
				}
			} else if req.Remote != "" {
				githubError(w, "invalid_request")
				return
			}
			if !validGithubRepo(req.Repo) {
				githubError(w, "invalid_repo")
				return
			}
			path = "/repos/" + req.Repo
		default:
			githubError(w, "invalid_request")
			return
		}
		g, code := s.githubSession()
		if code != "" {
			githubError(w, code)
			return
		}
		repo, code = g.repository(r.Context(), path, p.GitHubRepoID, 0)
		if code != "" {
			githubError(w, code)
			return
		}
	} else {
		req.Remote = ""
	}
	updated, code := s.saveGithubBinding(p, repo, req.Remote)
	if code != "" {
		githubError(w, code)
		return
	}
	if s.sup != nil {
		s.sup.wakeSubscribers()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "project": updated})
}

func (s *Server) saveGithubBinding(before *Project, repo githubRepo, remote string) (*Project, string) {
	projectStore.Lock()
	defer projectStore.Unlock()
	for _, p := range projectStore.list {
		if p == nil || p.ID != before.ID {
			continue
		}
		if !p.UpdatedAt.Equal(before.UpdatedAt) {
			return nil, "project_changed"
		}
		old := *p
		p.GitHubRepo, p.GitHubRepoID, p.GitHubRemote = repo.Name, repo.ID, remote
		p.UpdatedAt = time.Now()
		if err := s.saveProjectsLocked(); err != nil {
			*p = old
			return nil, "storage_error"
		}
		cp := *p
		return &cp, ""
	}
	return nil, "project_not_found"
}
