package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// newSuper opens separate read and write pools for an on-disk herd.db.
// Close both before TempDir cleanup, including on early test failures.
func openTestSuper(t *testing.T, srv *Server, dir string) *Super {
	t.Helper()
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		if err := sp.closeDB(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return sp
}

func TestSuperClosesBothPools(t *testing.T) {
	dir := t.TempDir()
	var sp *Super
	t.Run("open", func(t *testing.T) {
		sp = openTestSuper(t, &Server{home: dir}, dir)
		if sp.roDB == nil || sp.roDB == sp.db {
			t.Fatal("expected separate pools for an on-disk database")
		}
	})
	if sp != nil && (sp.db.Ping() == nil || sp.roDB.Ping() == nil) {
		t.Fatal("database pool still open after test cleanup")
	}
}

func newTestServerEnv(t *testing.T) (*Server, *Super) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".collie")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		fleet:          newFleet("hub", home),
		home:           home,
		web:            fstest.MapFS{},
		dispatchQuota:  func(string) (MachineQuota, bool) { return MachineQuota{}, false },
		dispatchModels: func(context.Context, string, string) (*ModelInfo, error) { return nil, nil },
	}
	sp := openTestSuper(t, srv, dir)
	srv.sup = sp
	t.Cleanup(func() {
		sp.cancelRouterRetry()
		sp.cancelAllOfflineQueueWakes()
	})
	return srv, sp
}

type nodeHTTPTransport struct {
	handler http.Handler
}

func (c *nodeHTTPTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	if r.URL.Path == "/api/quota" {
		writeJSON(rec, 200, MachineQuota{Agents: []AgentQuota{
			{Kind: "codex", Status: "ok"},
			{Kind: "agy", Status: "ok"},
		}})
		return rec.Result(), nil
	}
	c.handler.ServeHTTP(rec, r)
	return rec.Result(), nil
}

type runtimeFixture struct {
	hub, node    *Server
	sp           *Super
	routerDriver *stubRouterDriver
	tunnel       *nodeHTTPTransport
	receiptDir   string
	api          *http.ServeMux
	machine      *Machine
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	hub, sp := newTestServerEnv(t)
	hubReceiptDir := t.TempDir()
	hub.initReceipts(hubReceiptDir)
	if hub.receipts == nil {
		t.Fatal("hub receipt storage")
	}
	// Local dispatch tests can replace the fixture's storage and engine.
	receipts := hub.receipts
	t.Cleanup(func() { receipts.Close() })
	routerDrv := newStubRouterDriver("fixture-router-session")
	hubEM, err := NewEngineManager(4, 128, func() EngineDriver { return routerDrv })
	if err != nil {
		t.Fatal(err)
	}
	hubEM.factories[acpDriver] = func() EngineDriver { return routerDrv }
	hubEM.journal = hub.receipts
	hub.engines = hubEM
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hubEM.Close(ctx)
	})
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()
	if _, err := sp.openRouterEngine(context.Background(), &Machine{ID: "", Name: "hub", Local: true, Online: true}, "codex", sp.routerDir(), "", ""); err != nil {
		t.Fatalf("open fixture router engine: %v", err)
	}
	node, _ := newTestServerEnv(t)
	node.node = true
	node.sup = nil
	receiptDir := t.TempDir()
	node.initReceipts(receiptDir)
	if node.receipts == nil {
		t.Fatal("node receipt storage")
	}
	t.Cleanup(func() { node.receipts.Close() })
	em, err := NewEngineManager(8, 128, func() EngineDriver { return newStubRouterDriver("fixture-worker-session") })
	if err != nil {
		t.Fatal(err)
	}
	em.factories[acpDriver] = func() EngineDriver { return newStubRouterDriver("fixture-worker-session") }
	em.journal = node.receipts
	node.engines = em
	t.Cleanup(node.closeEngines)
	for _, kind := range []string{"codex", "agy"} {
		old, ok := binCache.Swap(kind, "fixture-"+kind)
		t.Cleanup(func() {
			if ok {
				binCache.Store(kind, old)
			} else {
				binCache.Delete(kind)
			}
		})
	}
	tunnel := &nodeHTTPTransport{handler: node.NodeRoutes()}
	machine := &Machine{
		ID:              "win",
		Name:            "Windows",
		OS:              "windows",
		Home:            "C:/repo",
		Online:          true,
		Agents:          []string{"codex", "agy"},
		EngineCaps:      []string{treeCap, identityCap, receiptCap, replayCap, engineCapability, "agy:acp:v1"},
		attemptReceipts: true,
		client:          &http.Client{Transport: tunnel},
	}
	hub.fleet.attach(machine)
	api := http.NewServeMux()
	hub.web = fstest.MapFS{}
	hub.token = "fixture"
	hub.auths = newAuth(sp.db, hub.token)
	hub.auths.devices[hashToken("win-fixture")] = &Device{ID: "win", Kind: "machine"}
	hub.superRoutes(api)
	return &runtimeFixture{hub, node, sp, routerDrv, tunnel, receiptDir, api, machine}
}

func (f *runtimeFixture) post(t *testing.T, path string, body any, status int) map[string]any {
	t.Helper()
	return f.postAs(t, "fixture", path, body, status)
}

func (f *runtimeFixture) postAs(t *testing.T, token, path string, body any, status int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/super/"+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s = %d, want %d: %s", path, rec.Code, status, rec.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *runtimeFixture) spawn(t *testing.T, name, request string) map[string]any {
	t.Helper()
	return f.post(t, "spawn", map[string]string{"by": "human", "machine": "win", "kind": "codex", "task": "test task", "name": name, "request_id": request, "task_id": "task"}, 202)
}

func (f *runtimeFixture) report(t *testing.T, id, event, text string) {
	t.Helper()
	f.post(t, "report", map[string]string{"attempt_id": id, "task_id": "task", "event_id": event, "text": text}, 200)
}

func submitForReview(t *testing.T, f *runtimeFixture) string {
	t.Helper()
	res := f.post(t, "spawn", map[string]any{"machine": "win", "task": "original goal\nDeploy the release.", "kind": "codex", "model": "mock-model", "cwd": "C:/repo", "name": "implementer", "task_id": "task", "acceptance": []AcceptanceCriterion{{"A", "already verified behavior"}, {"B", "missing behavior"}}}, 202)
	f.sp.tick(context.Background())
	id := res["attempt_id"].(string)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "IMPLEMENTER_SELF_ASSESSMENT", "artifacts": []ReportArtifact{{"BIASED_LABEL", "git:abc123"}, {"log", "output/test.log"}}}, 200)
	return id
}

func targetedBody(id string) map[string]any {
	return map[string]any{"task_id": "task", "attempt_id": id, "request_id": "round-1", "checks": []ReportCheck{{"B", "failed", "exit code 17"}, {"A", "passed", "private passing evidence"}}}
}

func requireContent(t *testing.T, text string, want, exclude []string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q in %q", s, text)
		}
	}
	for _, s := range exclude {
		if strings.Contains(text, s) {
			t.Errorf("unexpected %q in %q", s, text)
		}
	}
}
