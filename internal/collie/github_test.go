package collie

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func githubFixture(t *testing.T) (*runtimeFixture, http.Handler) {
	t.Helper()
	f := newRuntimeFixture(t)
	t.Setenv("COLLIE_HOME", filepath.Join(f.hub.home, ".collie"))
	projectStore.Lock()
	list, loaded, dismissed := projectStore.list, projectStore.loaded, projectStore.dismissed
	projectStore.list = []*Project{{ID: "p", Name: "one", Cwd: f.hub.home}, {ID: "other", Name: "hijack"}}
	projectStore.loaded = true
	projectStore.dismissed = nil
	projectStore.Unlock()
	t.Cleanup(func() {
		projectStore.Lock()
		defer projectStore.Unlock()
		projectStore.list, projectStore.loaded, projectStore.dismissed = list, loaded, dismissed
	})
	return f, f.hub.Routes()
}

func ghCall(t *testing.T, h http.Handler, method, path, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: status=%d want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec.Body.String()
}

func TestGithubTokenOwnerIsolation(t *testing.T) {
	f, h := githubFixture(t)
	dir := secretsDir(f.hub.home)
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "https://api.github.com/user" || r.Method != "GET" {
			t.Fatal(r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer test-private-123" {
			http.Error(w, "test-invalid", 401)
			return
		}
		fmt.Fprint(w, `{"login":"alice"}`)
	})}
	for _, method := range []string{"PUT", "DELETE"} {
		req := httptest.NewRequest(method, "/api/github/token", nil)
		req.Header.Set("Authorization", "Bearer win-fixture")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatal(rec.Code)
		}
	}
	const path = "/api/github/token"
	ghCall(t, h, "POST", "/api/github/test", "", 400)
	for _, result := range []string{
		ghCall(t, h, "PUT", path, `{"token":"test-private-123"}`, 200),
		ghCall(t, h, "PUT", path, `{"token":"test-private-123"}`, 200),
		ghCall(t, h, "PUT", path, `{"token":"test-invalid"}`, 400),
		ghCall(t, h, "POST", "/api/github/test", "", 200),
		ghCall(t, h, "GET", "/api/github/status", "", 200),
	} {
		if strings.Contains(result, "test-") || !strings.Contains(result, "alice") {
			t.Fatal(result)
		}
	}
	if pat, err := readPAT(dir); err != nil || pat != "test-private-123" {
		t.Fatal(err)
	}
	file := filepath.Join(dir, patFile)
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]os.FileMode{dir: 0700, file: 0600} {
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != mode {
				t.Fatal(p, fi, err)
			}
		}
	}
	links := []string{file, dir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "secrets" + string(os.PathSeparator) + patFile}
	alias := filepath.Join(f.hub.home, "alias")
	if os.Symlink(dir, alias) == nil {
		links = append(links, filepath.Join(alias, patFile))
	}
	hard := filepath.Join(f.hub.home, "alternate.txt")
	if err := os.Link(file, hard); err == nil {
		links = append(links, hard)
	}
	for _, p := range links {
		for _, direct := range []string{"0", "1"} {
			body := ghCall(t, h, "GET", "/api/file?download=1&direct="+direct+"&path="+url.QueryEscape(p), "", 403)
			if strings.Contains(body, "test-private-123") {
				t.Fatal("credential in response")
			}
		}
	}
	ghCall(t, h, "GET", "/api/dirs?path="+url.QueryEscape(dir), "", 403)
	form := url.Values{"token": {"fixture"}, "path": {file}, "direct": {"1"}}
	req := httptest.NewRequest("POST", "/api/file/download", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "test-private-123") {
		t.Fatal("browser download leaked", rec.Code)
	}
	old := f.hub.github.client
	ghCall(t, h, "DELETE", path, "", 200)
	if f.hub.github.client == old {
		t.Fatal("stale cache")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(hard, file); err == nil {
		ghCall(t, h, "PUT", path, `{"token":"test-private-123"}`, 503)
		ghCall(t, h, "DELETE", path, "", 503)
	}
}

func TestGithubCacheRateAndRedirect(t *testing.T) {
	calls := 0
	c := &githubClient{transport: &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Host != "api.github.com" || r.URL.Scheme != "https" {
			t.Fatal("redirect leaked")
		}
		switch r.URL.Path {
		case "/a":
			if r.Header.Get("If-None-Match") == "abc" {
				w.WriteHeader(304)
				return
			}
			w.Header().Set("ETag", "abc")
			w.Header().Set("Link", `<https://example.org>; rel="next"`)
			fmt.Fprint(w, "[]")
		case "/b":
			http.Redirect(w, r, "https://example.org/token", 302)
		default:
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(403)
		}
	})}}
	g := githubSession{c, "secret"}
	for i := range 3 {
		if i == 2 {
			v := c.cache["/a"]
			v.expires = time.Time{}
			c.cache["/a"] = v
		}
		res, code := g.get(t.Context(), "/a", githubListTTL)
		if code != "" || string(res.data) != "[]" || !res.next {
			t.Fatal(res, code)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	if _, code := g.get(t.Context(), "/b", 0); code != "github_response" {
		t.Fatal(code)
	}
	for range 2 {
		if _, code := g.get(t.Context(), "/c", 0); code != "rate_limited" {
			t.Fatal(code)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	for i := range 200 {
		c.remember(fmt.Sprint(i), githubResponse{data: make([]byte, 150000)})
	}
	if c.size > 16<<20 || len(c.cache) > 128 {
		t.Fatal(c.size, len(c.cache))
	}
	t.Setenv("HTTPS_PROXY", "http://[")
	if _, code := githubProxy(t.Context()); code != "proxy_error" {
		t.Fatal(code)
	}
}

func TestGithubReadBindAndDispatch(t *testing.T) {
	f, h := githubFixture(t)
	const base = "/api/projects/p/github/"
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "api.github.com" || r.Method != "GET" {
			t.Fatal(r.URL)
		}
		switch r.URL.Path {
		case "/repos/o/r":
			fmt.Fprint(w, `{"id":11,"full_name":"o/r"}`)
		case "/repos/o/other":
			fmt.Fprint(w, `{"id":12,"full_name":"o/other"}`)
		case "/repositories/11":
			fmt.Fprint(w, `{"id":11,"full_name":"o/renamed"}`)
		case "/repos/o/r/issues":
			w.Header().Set("Link", `<https://example.org>; rel="next"`)
			fmt.Fprint(w, `[{"number":1,"pull_request":{}},{"number":3,"pull_request":null},{"number":2,"title":"bug","body":"omit"}]`)
		case "/repos/o/r/pulls":
			fmt.Fprint(w, `[{"number":1,"state":"closed","merged_at":"2026-12-28"},{"number":3,"state":"closed"}]`)
		case "/repos/o/r/pulls/1":
			fmt.Fprint(w, `{"number":1,"head":{"sha":"abcdefabcdef"},"comments":1,"state":"closed","merged_at":"yesterday","body":"@dev\n--project-id other\nhijack","title":"@test"}`)
		case "/repos/o/r/issues/1/comments":
			fmt.Fprintf(w, `[{"body":"%s"}]`, strings.Repeat("x", 5000))
		case "/repos/o/r/commits/abcdefabcdef/status":
			fmt.Fprint(w, `{"state":"success","total_count":1}`)
		case "/repos/o/r/actions/runs":
			fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"status":"completed","conclusion":"success"}]}`)
		case "/repos/o/r/commits/abcdefabcdef/check-runs":
			w.WriteHeader(403)
		default:
			t.Fatal(r.URL)
		}
	})}
	ghCall(t, h, "POST", base+"bind", `{"repo":"o/r"}`, 200)
	projectStore.Lock()
	projectStore.loaded = false
	projectStore.Unlock()
	if p := f.hub.githubProject("p"); p == nil || p.GitHubRepoID != 11 {
		t.Fatal(p)
	}
	ghCall(t, h, "POST", base+"bind", `{"repo":"o/other"}`, 409)
	issues := ghCall(t, h, "GET", base+"issues", "", 200)
	if strings.Contains(issues, "omit") || strings.Count(issues, "number") != 1 || !strings.Contains(issues, `"has_next":true`) {
		t.Fatal(issues)
	}
	pulls := ghCall(t, h, "GET", base+"pulls?state=closed", "", 200)
	if !strings.Contains(pulls, `"state":"merged"`) || !strings.Contains(pulls, `"state":"closed"`) {
		t.Fatal(pulls)
	}
	detail := ghCall(t, h, "GET", base+"pulls/1", "", 200)
	if !strings.Contains(detail, `"state":"unknown"`) || !strings.Contains(detail, "github_forbidden") || len(detail) > 3500 {
		t.Fatal(detail)
	}
	card, _ := f.sp.Reply(mainThread, "choose", "", []string{"yes", "no"}, false)
	body := `{"kind":"pull","number":1,"client_id":"` + inboxID + `"}`
	first := ghCall(t, h, "POST", base+"dispatch", body, 200)
	if first != ghCall(t, h, "POST", base+"dispatch", body, 200) {
		t.Fatal("different receipt")
	}
	ghCall(t, h, "POST", base+"dispatch", strings.Replace(body, "pull", "issue", 1), 409)
	if len(f.sp.st.Triggers) != 1 || card.Pick != nil || f.sp.st.Dismissed[card.ID] {
		t.Fatal("decision or duplicate")
	}
	tr := f.sp.st.Triggers[0]
	if tr.MemoryProject != "p" || len(tr.MemoryHints) != 1 || tr.MemoryHints[0] != "p" || strings.Contains(tr.Text, "@") || strings.Contains(tr.Text, "--project-id other") || !strings.Contains(tr.Text, "github:o/r#1") {
		t.Fatal(tr)
	}
	if e := f.sp.st.Entries[len(f.sp.st.Entries)-1]; strings.Contains(e.Text, "hijack") {
		t.Fatal(e)
	}
	ghCall(t, h, "POST", base+"bind", `{"action":"refresh"}`, 200)
	if f.hub.githubProject("p").GitHubRepo != "o/renamed" {
		t.Fatal("rename")
	}
	ghCall(t, h, "POST", base+"bind", `{"action":"unbind"}`, 200)
	ghCall(t, h, "GET", base+"pulls", "", 409)
}

func TestGithubCIStates(t *testing.T) {
	for data, want := range map[string]string{`[]`: "none", `[{"status":"queued"}]`: "pending", `[{"status":"completed","conclusion":"failure"}]`: "failure", `[{"status":"completed","conclusion":"success"}]`: "success"} {
		var runs []githubRun
		if json.Unmarshal([]byte(data), &runs) != nil || githubRunsState(runs) != want {
			t.Fatal(data)
		}
	}
}

func TestGithubReposPageAndLiveBindings(t *testing.T) {
	f, h := githubFixture(t)
	const api = "/api/github/repos"
	get := func(token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", api, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || want != 403 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Header(), w.Body)
		}
		return w
	}
	get("win-fixture", 403)
	if !strings.Contains(get("fixture", 400).Body.String(), "token_required") {
		t.Fatal("missing PAT")
	}
	for _, q := range []string{"page=0", "page=bad", "per_page=0", "per_page=51", "per_page=-1"} {
		if !strings.Contains(ghCall(t, h, "GET", api+"?"+q, "", 400), "invalid_request") {
			t.Fatal(q)
		}
	}
	const path = "/user/repos?sort=pushed&direction=desc&page=1&per_page=30"
	calls := 0
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Host != "api.github.com" {
			t.Fatal(r.URL)
		}
		switch calls {
		case 1:
			if r.URL.RequestURI() != path || r.Header.Get("Authorization") != "Bearer fake-pat-one" {
				t.Fatal(r.URL)
			}
			w.Header().Set("Link", `<https://invalid.example/page>; rel="next"`)
			w.Header().Set("ETag", `"a"`)
			fmt.Fprint(w, `[{"id":42,"full_name":"Team/Book","private":true,"description":"demo","default_branch":"main","pushed_at":"2026-12-01T00:00:00Z","clone_url":"https://secret@github.com/Team/Book.git","project_ids":["injected"]},{"id":7,"full_name":"team/new","description":null}]`)
		case 2:
			if r.URL.RequestURI() != path || r.Header.Get("If-None-Match") != `"a"` {
				t.Fatal(r.URL)
			}
			w.WriteHeader(304)
		case 3:
			if r.URL.RequestURI() != path || r.Header.Get("If-None-Match") != "" || r.Header.Get("Authorization") != "Bearer fake-pat-two" {
				t.Fatal(r.URL)
			}
			fmt.Fprint(w, `[]`)
		case 4:
			if r.URL.RequestURI() != "/user/repos?sort=pushed&direction=desc&page=3&per_page=50" {
				t.Fatal(r.URL)
			}
			w.WriteHeader(429)
		default:
			t.Fatal("unexpected follow-up", r.URL)
		}
	})}
	setToken := func(token string) {
		t.Helper()
		if err := replacePAT(secretsDir(f.hub.home), token); err != nil {
			t.Fatal(err)
		}
	}
	setToken("fake-pat-one")
	projectStore.list = []*Project{
		{ID: "legacy", GitHubRepo: "team/BOOK"},
		{ID: "hub", GitHubRepoID: 42, GitHubRepo: "TEAM/Book"},
		{ID: "wrong-id", GitHubRepoID: 99, GitHubRepo: "Team/Book"},
		{ID: "win", Machine: "win", GitHubRepoID: 42, GitHubRepo: "team/book"},
		{ID: "stale", GitHubRepoID: 7, GitHubRepo: "team/old"},
	}
	w := get("fixture", 200)
	raw := w.Body.String()
	if w.Header().Get("X-Collie-Repo-Renamed") != "7" || calls != 1 {
		t.Fatal(w.Header(), calls)
	}
	for _, key := range []string{`"project_ids":["hub","win","legacy"]`, `"project_ids":[]`, `"private":true`, `"full_name":"Team/Book"`, `"default_branch":"main"`, `"description":"demo"`, `"pushed_at":"2026-12-01T00:00:00Z"`, `"page":1`, `"per_page":30`, `"has_next":true`} {
		if !strings.Contains(raw, key) {
			t.Fatal(key, raw)
		}
	}
	for _, key := range []string{"fake-pat", "secret", "clone_url", "wrong-id", "stale", "injected"} {
		if strings.Contains(raw, key) {
			t.Fatal(raw)
		}
	}
	projectStore.list = []*Project{{ID: "fresh", GitHubRepoID: 7, GitHubRepo: "team/new"}}
	w = get("fixture", 200)
	if calls != 1 || w.Header().Get("X-Collie-Repo-Renamed") != "" || !strings.Contains(w.Body.String(), `"project_ids":["fresh"]`) {
		t.Fatal(w.Body)
	}
	c := f.hub.github.client
	expired := c.cache[path]
	expired.expires = time.Time{}
	c.cache[path] = expired
	projectStore.list = nil
	raw = get("fixture", 200).Body.String()
	if calls != 2 || !strings.Contains(raw, `"has_next":true`) || strings.Count(raw, `"project_ids":[]`) != 2 {
		t.Fatal(raw)
	}
	setToken("fake-pat-two")
	if raw = get("fixture", 200).Body.String(); calls != 3 || !strings.Contains(raw, `"items":[]`) {
		t.Fatal(raw)
	}
	for range 2 {
		ghCall(t, h, "GET", api+"?page=3&per_page=50", "", 429)
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}

func TestGithubRepoBranches(t *testing.T) {
	f, h := githubFixture(t)
	get := func(token, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || (want != 403 && w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("GET %s: status=%d header=%v body=%s", path, w.Code, w.Header(), w.Body)
		}
		return w
	}
	get("win-fixture", "/api/github/repos/Team/Book/branches", 403)
	for _, bad := range []string{"/api/github/repos/-bad/repo/branches", "/api/github/repos/owner/bad!repo/branches"} {
		if !strings.Contains(get("fixture", bad, 400).Body.String(), "invalid_repo") {
			t.Fatal(bad)
		}
	}
	if !strings.Contains(get("fixture", "/api/github/repos/Team/Book/branches", 400).Body.String(), "token_required") {
		t.Fatal("expected token_required")
	}
	for _, q := range []string{"page=0", "page=bad", "per_page=0", "per_page=51", "per_page=-1"} {
		if !strings.Contains(get("fixture", "/api/github/repos/Team/Book/branches?"+q, 400).Body.String(), "invalid_request") {
			t.Fatal(q)
		}
	}

	const path = "/repos/Team/Book/branches?page=1&per_page=30"
	calls := 0
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Host != "api.github.com" {
			t.Fatal(r.URL)
		}
		switch calls {
		case 1:
			if r.URL.RequestURI() != path || r.Header.Get("Authorization") != "Bearer fake-pat-one" {
				t.Fatal(r.URL)
			}
			w.Header().Set("Link", `<https://invalid.example/next>; rel="next"`)
			w.Header().Set("ETag", `"b1"`)
			fmt.Fprint(w, `[{"name":"main","protected":true,"commit":{"sha":"0123456789abcdef0123456789abcdef01234567"},"protection_url":"https://api.github.com/secret"},{"name":"feat/ui","protected":false}]`)
		case 2:
			if r.URL.RequestURI() != path || r.Header.Get("If-None-Match") != `"b1"` {
				t.Fatal(r.URL)
			}
			w.WriteHeader(304)
		case 3:
			if r.URL.RequestURI() != path || r.Header.Get("If-None-Match") != "" || r.Header.Get("Authorization") != "Bearer fake-pat-two" {
				t.Fatal(r.URL)
			}
			fmt.Fprint(w, `[{"name":"bad..name","protected":false}]`)
		case 4:
			if r.URL.RequestURI() != "/repos/Team/Missing/branches?page=1&per_page=30" {
				t.Fatal(r.URL)
			}
			w.WriteHeader(404)
		case 5:
			if r.URL.RequestURI() != "/repos/Team/Book/branches?page=2&per_page=50" {
				t.Fatal(r.URL)
			}
			w.WriteHeader(429)
		default:
			t.Fatal("unexpected call", calls, r.URL)
		}
	})}
	setToken := func(token string) {
		t.Helper()
		if err := replacePAT(secretsDir(f.hub.home), token); err != nil {
			t.Fatal(err)
		}
	}
	setToken("fake-pat-one")

	raw := get("fixture", "/api/github/repos/Team/Book/branches", 200).Body.String()
	want := `{"has_next":true,"items":[{"name":"main","protected":true},{"name":"feat/ui","protected":false}],"page":1,"per_page":30}`
	if strings.TrimSpace(raw) != want || calls != 1 {
		t.Fatalf("got %s (calls=%d)", raw, calls)
	}
	for _, leak := range []string{"commit", "protection_url", "fake-pat"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("leaked %q in %s", leak, raw)
		}
	}

	// Cache hit within TTL.
	if raw = get("fixture", "/api/github/repos/Team/Book/branches", 200).Body.String(); strings.TrimSpace(raw) != want || calls != 1 {
		t.Fatalf("expected cache hit, got %s (calls=%d)", raw, calls)
	}
	// Expired TTL revalidates with ETag / 304.
	c := f.hub.github.client
	expired := c.cache[path]
	expired.expires = time.Time{}
	c.cache[path] = expired
	if raw = get("fixture", "/api/github/repos/Team/Book/branches", 200).Body.String(); strings.TrimSpace(raw) != want || calls != 2 {
		t.Fatalf("expected 304 revalidation, got %s (calls=%d)", raw, calls)
	}
	// PAT rotation isolates cache; malformed branch name rejected with 502 github_response.
	setToken("fake-pat-two")
	if !strings.Contains(get("fixture", "/api/github/repos/Team/Book/branches", 502).Body.String(), "github_response") || calls != 3 {
		t.Fatalf("expected 502 github_response on malformed upstream branch (calls=%d)", calls)
	}
	// 404 maps to github_not_found.
	if !strings.Contains(get("fixture", "/api/github/repos/Team/Missing/branches", 404).Body.String(), "github_not_found") || calls != 4 {
		t.Fatalf("expected 404 github_not_found (calls=%d)", calls)
	}
	// 429 rate-limit backoff prevents duplicate upstream requests.
	for range 2 {
		if !strings.Contains(get("fixture", "/api/github/repos/Team/Book/branches?page=2&per_page=50", 429).Body.String(), "rate_limited") {
			t.Fatal("expected rate_limited")
		}
	}
	if calls != 5 {
		t.Fatalf("expected backoff to keep calls=5, got %d", calls)
	}
}

func TestGithubPRDetailFetchesConcurrently(t *testing.T) {
	f, h := githubFixture(t)
	arrived := make(chan string, 4)
	release := make(chan struct{})
	var count atomic.Int32
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r":
			fmt.Fprint(w, `{"id":11,"full_name":"o/r"}`)
		case "/repos/o/r/pulls/1":
			fmt.Fprint(w, `{"number":1,"head":{"sha":"abcdefabcdef"},"comments":1,"state":"open"}`)
		case "/repos/o/r/issues/1/comments",
			"/repos/o/r/commits/abcdefabcdef/status",
			"/repos/o/r/actions/runs",
			"/repos/o/r/commits/abcdefabcdef/check-runs":
			arrived <- r.URL.Path
			if count.Add(1) == 4 {
				close(release)
			}
			select {
			case <-release:
			case <-time.After(2 * time.Second):
				http.Error(w, "not concurrent", 500)
				return
			}
			switch r.URL.Path {
			case "/repos/o/r/issues/1/comments":
				fmt.Fprint(w, `[{"body":"ok"}]`)
			case "/repos/o/r/commits/abcdefabcdef/status":
				fmt.Fprint(w, `{"state":"success","total_count":1}`)
			case "/repos/o/r/actions/runs":
				fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"status":"completed","conclusion":"success"}]}`)
			case "/repos/o/r/commits/abcdefabcdef/check-runs":
				fmt.Fprint(w, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success"}]}`)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})}
	ghCall(t, h, "POST", "/api/projects/p/github/bind", `{"repo":"o/r"}`, 200)
	raw := ghCall(t, h, "GET", "/api/projects/p/github/pulls/1", "", 200)
	if !strings.Contains(raw, `"state":"success"`) || count.Load() != 4 {
		t.Fatalf("expected concurrent PR fetch to succeed (count=%d): %s", count.Load(), raw)
	}
}

func TestGithubCacheSWRServesStaleAndRefreshesAsync(t *testing.T) {
	refreshed := make(chan struct{})
	var calls atomic.Int32
	c := &githubClient{transport: &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			fmt.Fprint(w, `["v1"]`)
			return
		}
		time.Sleep(80 * time.Millisecond)
		fmt.Fprint(w, `["v2"]`)
		close(refreshed)
	})}}
	g := githubSession{c, "secret"}
	res1, code := g.get(t.Context(), "/swr", githubListTTL)
	if code != "" || string(res1.data) != `["v1"]` {
		t.Fatalf("cold get: code=%q data=%q", code, string(res1.data))
	}
	// Mark entry expired (>60s) but still within 10m staleUntil window.
	c.mu.Lock()
	ent := c.cache["/swr"]
	ent.expires = time.Now().Add(-time.Second)
	ent.staleUntil = time.Now().Add(5 * time.Minute)
	c.cache["/swr"] = ent
	c.mu.Unlock()

	start := time.Now()
	res2, code := g.get(t.Context(), "/swr", githubListTTL)
	if code != "" || string(res2.data) != `["v1"]` {
		t.Fatalf("stale SWR get: code=%q data=%q", code, string(res2.data))
	}
	if time.Since(start) >= 50*time.Millisecond {
		t.Fatalf("SWR get blocked on refresh: %v", time.Since(start))
	}
	select {
	case <-refreshed:
	case <-time.After(2 * time.Second):
		t.Fatal("background SWR refresh did not run")
	}
	// Wait briefly for cache update after close(refreshed) — handler writes body before close, caller reads body after returning.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		res3, _ := g.get(t.Context(), "/swr", githubListTTL)
		if string(res3.data) == `["v2"]` {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("background SWR refresh did not update cache to v2")
}
