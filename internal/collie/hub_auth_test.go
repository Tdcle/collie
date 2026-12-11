package collie

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHubCredentialMatrix(t *testing.T) {
	f := newRuntimeFixture(t)
	f.hub.auths.devices[hashToken("browser")] = &Device{ID: "phone", Kind: "browser"}
	h := f.hub.Routes()
	// For mutations with side effects, malformed input yields a handler-level
	// 400 for authorized callers. Pairing and settings also exercise real writes.
	for _, tc := range []struct {
		method, path, body     string
		owner, node, anonymous int
	}{
		{"GET", "/api/session", "", 200, 403, 401},
		{"GET", "/api/super/settings", "", 200, 403, 401},
		{"POST", "/api/super/settings", `{"policies":[]}`, 200, 403, 401},
		{"POST", "/api/pair/new", `{"kind":"browser"}`, 200, 403, 401},
		{"POST", "/api/devices/missing/rename", "{}", 400, 403, 401},
		{"POST", "/api/hubs", "{", 400, 403, 401},
		{"POST", "/api/super/memory", "{", 400, 403, 401},
		{"POST", "/api/super/skills", "{", 400, 403, 401},
		{"POST", "/api/super/requests/test/resolve", "{", 400, 403, 401},
		{"GET", "/api/super/ledger/events", "", 200, 200, 401},
		{"GET", "/api/super/eval", "", 200, 200, 401},
		{"GET", "/api/super/project-memory/proposals", "", 200, 403, 401},
		{"POST", "/api/super/project-memory/commit", "{}", 400, 403, 401},
		{"POST", "/api/super/report", "{", 400, 400, 401},
		{"GET", "/api/super/project-memory/search", "", 400, 400, 401},
		{"GET", "/api/super/project-memory/show", "", 400, 400, 401},
		{"POST", "/api/super/project-memory/propose", "{", 400, 400, 401},
		{"POST", "/api/super/tasks/task/accept", "{", 400, 400, 401},
		{"POST", "/api/super/ledger/rework", "{", 400, 400, 401},
		{"POST", "/api/super/exec", "{", 400, 403, 401},
		{"POST", "/api/super/spawn", "{", 400, 403, 401},
		{"POST", "/api/super/reply", "{", 400, 403, 401},
		{"OPTIONS", "/api/super/send", "", 204, 403, 401},
		{"POST", "/api/super/send", "{", 400, 403, 401},
		{"POST", "/api/super/stop", "{", 400, 403, 401},
		{"GET", "/api/super/timers", "", 200, 403, 401},
		{"POST", "/api/super/timers", "{", 400, 403, 401},
		{"GET", "/api/node/connect", "", 401, 400, 401}, // only a machine reaches the upgrade check
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			for _, principal := range []struct {
				token string
				want  int
			}{
				{"browser", tc.owner}, {"fixture", tc.owner}, {"win-fixture", tc.node}, {"", tc.anonymous},
			} {
				r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				if principal.token == "browser" {
					r.AddCookie(&http.Cookie{Name: cookieName, Value: principal.token})
				} else if principal.token != "" {
					r.Header.Set("Authorization", "Bearer "+principal.token)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != principal.want {
					t.Errorf("identity %q: got %d, want %d: %s", principal.token, w.Code, principal.want, w.Body.String())
				}
			}
		})
	}
}

func TestRemoteRouterCLIScope(t *testing.T) {
	f := newRuntimeFixture(t)
	f.sp.routerActiveMachine = "win"
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	cfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "win-fixture"})
	if err := os.WriteFile(filepath.Join(dir, "node.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	router := filepath.Join(dir, "router")
	if err := os.Mkdir(router, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(router)
	for _, tc := range []struct {
		grant string
		want  int
	}{
		{f.hub.reviewGrant("win"), 403},
		{f.hub.machineGrant("router/cli/", "other"), 403},
		{f.hub.machineGrant("router/cli/", "win"), 204},
	} {
		if err := os.WriteFile(filepath.Join(router, routerCLIGrantFile), []byte(tc.grant), 0600); err != nil {
			t.Fatal(err)
		}
		resp, err := cliRequest("OPTIONS", "/api/super/send", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("send negotiation: got %s, want %d", resp.Status, tc.want)
		}
	}
	for _, path := range []string{"/api/super/settings", "/api/super/project-memory/proposals"} {
		if _, err := cliCall("GET", path, nil); err == nil {
			t.Fatalf("router CLI grant authorized %s", path)
		}
	}
	f.sp.mu.Lock()
	f.sp.routerActiveMachine = "other"
	f.sp.mu.Unlock()
	if _, err := cliCall("GET", "/api/super/timers", nil); err == nil {
		t.Fatal("inactive router retained its CLI authority")
	}
}

func TestNodeCLIReportWithArtifactAndLedger(t *testing.T) {
	f := newRuntimeFixture(t)
	id := f.spawn(t, "worker", "dispatch")["attempt_id"].(string)
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	t.Setenv("HERDR_PANE_ID", "new:p1")
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	cfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "win-fixture"})
	if err := os.WriteFile(filepath.Join(dir, "node.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	const artifact = "file:///fixture/result.txt"
	const draft = "file:///fixture/draft.txt"
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "BLOCKED: review draft", "artifacts": []ReportArtifact{{Name: "Draft", URI: draft}}}, 200)
	if err := cliReport([]string{"--attempt-id", id, "--artifact", artifact, "--artifact", draft, "--artifact", artifact, "done"}); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := f.sp.db.QueryRow("SELECT json_extract(payload_json,'$.artifacts[0].uri') FROM task_events WHERE attempt_id=? AND kind='report_result'", id).Scan(&stored); err != nil || stored != artifact {
		t.Fatalf("stored artifact %q: %v", stored, err)
	}
	if err := cliLedger([]string{"accept", "--attempt-id", id, "task"}); err != nil {
		t.Fatal(err)
	}
	f.sp.st.Workers["worker"].Ended = true
	want := []ReportArtifact{{Name: "Draft", URI: draft}, {URI: artifact}}
	check := func(path string) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		f.api.ServeHTTP(rec, req)
		var result struct {
			Workers []Worker `json:"workers"`
			Worker  Worker   `json:"worker"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %s (%v)", path, rec.Code, rec.Body, err)
		}
		w := result.Worker
		if path != "/api/super/worker/worker" {
			if len(result.Workers) != 1 {
				t.Fatalf("%s: got %d workers", path, len(result.Workers))
			}
			w = result.Workers[0]
		}
		if w.Name != "worker" || !slices.Equal(w.Artifacts, want) || w.DetailPending != strings.HasSuffix(path, "?workers=index") {
			t.Fatalf("%s: worker %q, detail_pending=%v, artifacts=%+v", path, w.Name, w.DetailPending, w.Artifacts)
		}
	}
	check("/api/super")
	check("/api/super?workers=index")
	check("/api/super/worker/worker")

	// Older worker rows have no projection. Both startup and archived detail
	// must recover the same ordered list from the ledger.
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec("UPDATE workers SET data=json_remove(data,'$.artifacts') WHERE name='worker'"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(f.sp.db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if w := reloaded.Workers["worker"]; w == nil || !slices.Equal(w.Artifacts, want) {
		t.Fatalf("reloaded worker: %+v", w)
	}
	delete(f.sp.st.Workers, "worker")
	check("/api/super/worker/worker")
}

func TestNodeAttemptScope(t *testing.T) {
	f := newRuntimeFixture(t)
	id := submitForReview(t, f)
	f.hub.auths.devices[hashToken("peer")] = &Device{ID: "peer", Kind: "machine"}
	for _, body := range []map[string]string{{"attempt_id": id}, {"task_id": "task"}, {"worker": "implementer"}} {
		body["text"] = "wrong node"
		f.postAs(t, "peer", "report", body, 403)
	}
	f.postAs(t, "peer", "ledger/rework", targetedBody(id), 403)
	f.postAs(t, "peer", "tasks/task/accept", map[string]string{"attempt_id": id}, 403)
	review := ledgerContract()
	review.TaskID, review.ReviewOfTaskID = "review", "task"
	ok := ledgerOK[TaskReceipt](t)
	ok(f.sp.ledger.Dispatch("review-dispatch", review))
	ok(f.sp.ledger.StartAttempt("review-start", AttemptSpec{TaskID: "review", AttemptID: "reviewer", Machine: "peer"}))
	f.postAs(t, "peer", "tasks/task/accept", map[string]string{"attempt_id": id}, 200)
}
