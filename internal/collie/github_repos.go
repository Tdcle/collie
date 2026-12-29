package collie

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type githubRepoItem struct {
	githubRepo
	Private       bool     `json:"private"`
	DefaultBranch string   `json:"default_branch"`
	PushedAt      string   `json:"pushed_at"`
	Description   string   `json:"description"`
	ProjectIDs    []string `json:"project_ids"`
}

// Never fall back to the name when a different immutable ID is recorded.
// Report stale bindings separately so they cannot become dispatch targets.
func (item *githubRepoItem) matchProjects(projects []*Project) (renamed bool) {
	item.ProjectIDs = []string{}
	var legacy []string
	for _, p := range projects {
		if p.GitHubRepoID != 0 && p.GitHubRepoID != item.ID {
			continue
		}
		sameName := strings.EqualFold(p.GitHubRepo, item.Name)
		switch {
		case p.GitHubRepoID == item.ID && !sameName:
			renamed = true
		case p.GitHubRepoID == item.ID:
			item.ProjectIDs = append(item.ProjectIDs, p.ID)
		case sameName:
			legacy = append(legacy, p.ID)
		}
	}
	item.ProjectIDs = append(item.ProjectIDs, legacy...)
	return renamed
}

func (s *Server) githubRepos(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	page, e1 := strconv.Atoi(firstNonEmpty(q.Get("page"), "1"))
	size, e2 := strconv.Atoi(firstNonEmpty(q.Get("per_page"), "30"))
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 50 {
		githubError(w, "invalid_request")
		return
	}
	g, code := s.githubSession()
	if code != "" {
		githubError(w, code)
		return
	}
	if g.token == "" {
		githubError(w, "token_required")
		return
	}
	path := fmt.Sprintf("/user/repos?sort=pushed&direction=desc&page=%d&per_page=%d", page, size)
	resp, code := g.get(r.Context(), path, githubListTTL)
	if code != "" {
		githubError(w, code)
		return
	}
	var items []githubRepoItem
	if json.Unmarshal(resp.data, &items) != nil || items == nil || len(items) > size {
		githubError(w, "github_response")
		return
	}
	projects := s.projectsSnapshot()
	var renamed []string
	for i := range items {
		item := &items[i]
		if item.ID <= 0 || !validGithubRepo(item.Name) {
			githubError(w, "github_response")
			return
		}
		item.Description = clip(item.Description, 512)
		item.DefaultBranch = clip(item.DefaultBranch, 256)
		item.PushedAt = clip(item.PushedAt, 40)
		if item.matchProjects(projects) {
			renamed = append(renamed, strconv.FormatInt(item.ID, 10))
		}
	}
	if len(renamed) > 0 {
		w.Header().Set("X-Collie-Repo-Renamed", strings.Join(renamed, ","))
	}
	writeJSON(w, 200, map[string]any{"items": items, "page": page, "per_page": size, "has_next": resp.next})
}

type githubBranchItem struct {
	Name      string `json:"name"`
	Protected bool   `json:"protected"`
}

func (s *Server) githubRepoBranches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fullName := r.PathValue("owner") + "/" + r.PathValue("repo")
	if !validGithubRepo(fullName) {
		githubError(w, "invalid_repo")
		return
	}
	q := r.URL.Query()
	page, e1 := strconv.Atoi(firstNonEmpty(q.Get("page"), "1"))
	size, e2 := strconv.Atoi(firstNonEmpty(q.Get("per_page"), "30"))
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 50 {
		githubError(w, "invalid_request")
		return
	}
	g, code := s.githubSession()
	if code != "" {
		githubError(w, code)
		return
	}
	if g.token == "" {
		githubError(w, "token_required")
		return
	}
	path := fmt.Sprintf("/repos/%s/branches?page=%d&per_page=%d", fullName, page, size)
	resp, code := g.get(r.Context(), path, githubListTTL)
	if code != "" {
		githubError(w, code)
		return
	}
	var items []githubBranchItem
	if json.Unmarshal(resp.data, &items) != nil || items == nil || len(items) > size {
		githubError(w, "github_response")
		return
	}
	out := make([]githubBranchItem, 0, len(items))
	for _, item := range items {
		if !validComposerBranch(item.Name) {
			githubError(w, "github_response")
			return
		}
		out = append(out, githubBranchItem{Name: item.Name, Protected: item.Protected})
	}
	writeJSON(w, 200, map[string]any{"items": out, "page": page, "per_page": size, "has_next": resp.next})
}
