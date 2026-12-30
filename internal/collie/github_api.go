package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

func (s *Server) githubRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	for _, route := range []string{"GET /api/github/status", "PUT /api/github/token", "DELETE /api/github/token", "POST /api/github/test"} {
		api(route, s.githubToken)
	}
	api("GET /api/github/repos", s.githubRepos)
	api("GET /api/github/repos/{owner}/{repo}/branches", s.githubRepoBranches)
	api("POST /api/git/inspect", s.gitInspect)
	const project = "/api/projects/{id}/"
	api("POST "+project+"github/bind", s.githubBind)
	api("POST "+project+"github/dispatch", s.githubDispatch)
	for _, kind := range []string{"pulls", "issues"} {
		path := "GET " + project + "github/" + kind
		api(path, s.githubRead(kind))
		api(path+"/{number}", s.githubRead(kind))
	}
	api("GET "+project+"git", s.branchAPI("inspect"))
	for _, op := range []string{"switch", "create"} {
		api("POST "+project+"git/"+op, s.branchAPI(op))
	}
}

func githubHTTPStatus(code string) int {
	switch code {
	case "invalid_request", "invalid_branch", "invalid_repo", "invalid_token", "token_required", "not_git_repo":
		return 400
	case "github_forbidden":
		return 403
	case "project_not_found", "remote_not_found", "github_not_found", "branch_not_found":
		return 404
	case "repo_id_mismatch", "repo_unbound", "repo_renamed", "project_changed", "workspace_busy", "head_changed", "dirty_worktree", "node_upgrade_required", "branch_exists", "client_id_conflict":
		return 409
	case "rate_limited":
		return 429
	case "machine_offline", "secret_unavailable", "storage_error":
		return 503
	default:
		return 502
	}
}

func githubError(w http.ResponseWriter, code string) {
	writeJSON(w, githubHTTPStatus(code), map[string]string{"error_code": code})
}

type githubUser struct {
	Login string `json:"login"`
}
type githubRef struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}
type githubItem struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	Draft       bool            `json:"draft"`
	MergedAt    string          `json:"merged_at"`
	UpdatedAt   string          `json:"updated_at"`
	URL         string          `json:"html_url"`
	Body        string          `json:"body,omitempty"`
	User        githubUser      `json:"user"`
	Head        githubRef       `json:"head"`
	Base        githubRef       `json:"base"`
	Comments    int             `json:"comments"`
	PullRequest json.RawMessage `json:"pull_request,omitempty"`
}

func (i *githubItem) sanitize(repo, kind string, detail bool) {
	i.PullRequest = nil
	i.Title = clip(i.Title, 512)
	i.User.Login = clip(i.User.Login, 100)
	i.State = clip(i.State, 16)
	i.MergedAt = clip(i.MergedAt, 40)
	i.UpdatedAt = clip(i.UpdatedAt, 40)
	for _, ref := range []*githubRef{&i.Head, &i.Base} {
		ref.Ref = clip(ref.Ref, 256)
		if !isValidGitSHA(ref.SHA) {
			ref.SHA = ""
		}
	}
	if !detail {
		i.Body = ""
	} else {
		i.Body = clip(i.Body, 8192)
	}
	section := "issues"
	if kind == "pulls" {
		section = "pull"
		if i.MergedAt != "" {
			i.State = "merged"
		}
	}
	i.URL = fmt.Sprintf("https://github.com/%s/%s/%d", repo, section, i.Number)
}

type githubComment struct {
	User      githubUser `json:"user"`
	Body      string     `json:"body"`
	CreatedAt string     `json:"created_at"`
}

func (g githubSession) item(ctx context.Context, base, kind string, n int) (githubItem, string) {
	var item githubItem
	res, code := g.get(ctx, fmt.Sprintf("%s/%s/%d", base, kind, n), githubDetailTTL)
	if code != "" {
		return item, code
	}
	if json.Unmarshal(res.data, &item) != nil || item.Number != n {
		return item, "github_response"
	}
	if kind == "issues" && item.PullRequest != nil {
		return item, "github_not_found"
	}
	item.sanitize(strings.TrimPrefix(base, "/repos/"), kind, true)
	return item, ""
}

func (g githubSession) comments(ctx context.Context, base string, i githubItem) ([]githubComment, bool, string) {
	comments := []githubComment{}
	if i.Comments == 0 {
		return comments, false, ""
	}
	resp, code := g.get(ctx, fmt.Sprintf("%s/issues/%d/comments?per_page=10", base, i.Number), githubDetailTTL)
	if code != "" {
		return comments, false, code
	}
	if json.Unmarshal(resp.data, &comments) != nil || comments == nil {
		return []githubComment{}, false, "github_response"
	}
	comments = comments[:min(len(comments), 10)]
	for j := range comments {
		c := &comments[j]
		c.User.Login = clip(c.User.Login, 100)
		c.CreatedAt = clip(c.CreatedAt, 40)
		c.Body = clip(c.Body, 2048)
	}
	return comments, resp.next, ""
}

func (s *Server) githubRead(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p := s.githubProject(r.PathValue("id"))
		if p == nil {
			githubError(w, "project_not_found")
			return
		}
		ctx := r.Context()
		g, base, code := s.githubBound(ctx, p)
		if code != "" {
			githubError(w, code)
			return
		}
		if raw := r.PathValue("number"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				githubError(w, "invalid_request")
				return
			}
			item, code := g.item(ctx, base, kind, n)
			if code != "" {
				githubError(w, code)
				return
			}
			if kind == "pulls" {
				var (
					comments   []githubComment
					next       bool
					commentErr string
					ci         githubCI
					wg         sync.WaitGroup
				)
				wg.Add(2)
				go func() {
					defer wg.Done()
					comments, next, commentErr = g.comments(ctx, base, item)
				}()
				go func() {
					defer wg.Done()
					ci = g.ci(ctx, base, item.Head.SHA)
				}()
				wg.Wait()
				writeJSON(w, 200, map[string]any{"item": item, "comments": comments, "comments_has_next": next, "comments_error_code": commentErr, "ci": ci})
				return
			}
			comments, next, commentErr := g.comments(ctx, base, item)
			writeJSON(w, 200, map[string]any{"item": item, "comments": comments, "comments_has_next": next, "comments_error_code": commentErr})
			return
		}
		q := r.URL.Query()
		state := firstNonEmpty(q.Get("state"), "open")
		page, e1 := strconv.Atoi(firstNonEmpty(q.Get("page"), "1"))
		size, e2 := strconv.Atoi(firstNonEmpty(q.Get("per_page"), "20"))
		if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 50 || (state != "open" && state != "closed" && state != "all") {
			githubError(w, "invalid_request")
			return
		}
		path := fmt.Sprintf("%s/%s?state=%s&page=%d&per_page=%d", base, kind, state, page, size)
		resp, code := g.get(ctx, path, githubListTTL)
		if code != "" {
			githubError(w, code)
			return
		}
		var items []githubItem
		if json.Unmarshal(resp.data, &items) != nil || items == nil {
			githubError(w, "github_response")
			return
		}
		out := make([]githubItem, 0, size)
		for _, item := range items {
			if kind == "issues" && item.PullRequest != nil {
				continue
			}
			if item.Number <= 0 {
				githubError(w, "github_response")
				return
			}
			item.sanitize(p.GitHubRepo, kind, false)
			out = append(out, item)
			if len(out) == size {
				break
			}
		}
		writeJSON(w, 200, map[string]any{"items": out, "page": page, "per_page": size, "has_next": resp.next})
	}
}

type githubRun struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}
type githubCI struct {
	State   string            `json:"state"`
	Sources map[string]string `json:"sources"`
	Errors  map[string]string `json:"errors"`
}

func githubRunsState(runs []githubRun) string {
	state := "none"
	for _, r := range runs {
		if r.Status != "completed" {
			if r.Status == "" {
				return "unknown"
			}
			state = "pending"
			continue
		}
		switch r.Conclusion {
		case "failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale":
			return "failure"
		case "success":
			if state == "none" {
				state = "success"
			}
		case "neutral", "skipped":
		default:
			return "unknown"
		}
	}
	return state
}

func (g githubSession) ci(ctx context.Context, base, sha string) githubCI {
	ci := githubCI{State: "unknown", Sources: map[string]string{}, Errors: map[string]string{}}
	if !isValidGitSHA(sha) {
		ci.Errors["head"] = "github_response"
		return ci
	}
	commit := base + "/commits/" + sha
	sources := []struct{ name, path string }{
		{"statuses", commit + "/status"},
		{"actions", base + "/actions/runs?head_sha=" + sha + "&per_page=100"},
		{"checks", commit + "/check-runs?per_page=100"},
	}
	type ciSrcResult struct {
		name  string
		state string
		err   string
	}
	results := make([]ciSrcResult, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(i int, name, path string) {
			defer wg.Done()
			resp, code := g.get(ctx, path, githubCITTL)
			var payload struct {
				Total     *int        `json:"total_count"`
				State     string      `json:"state"`
				Workflows []githubRun `json:"workflow_runs"`
				Checks    []githubRun `json:"check_runs"`
			}
			state := "unknown"
			if code == "" && json.Unmarshal(resp.data, &payload) == nil && payload.Total != nil {
				if name == "statuses" {
					switch {
					case *payload.Total == 0:
						state = "none"
					case payload.State == "failure" || payload.State == "pending" || payload.State == "success":
						state = payload.State
					}
				} else {
					runs := payload.Workflows
					if name == "checks" {
						runs = payload.Checks
					}
					if runs != nil && len(runs) == *payload.Total && !resp.next {
						state = githubRunsState(runs)
					}
				}
			}
			errCode := ""
			if state == "unknown" {
				errCode = firstNonEmpty(code, "github_response")
			}
			results[i] = ciSrcResult{name: name, state: state, err: errCode}
		}(i, src.name, src.path)
	}
	wg.Wait()
	for _, res := range results {
		ci.Sources[res.name] = res.state
		if res.err != "" {
			ci.Errors[res.name] = res.err
		}
	}
	for _, priority := range []string{"failure", "unknown", "pending", "success"} {
		for _, state := range ci.Sources {
			if state == priority {
				ci.State = state
				return ci
			}
		}
	}
	return ci
}
