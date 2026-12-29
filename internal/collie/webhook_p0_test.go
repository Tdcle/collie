package collie

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func signGitHubPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookHMACVerificationAndKeyCompat(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook/{source}", s.webhook)

	const ghSecret = "whsec_test_secret_123"
	sp.mu.Lock()
	sp.st.Policies = []Policy{
		{Source: "webhook:github", Action: "respond", Secret: ghSecret},
		{Source: "webhook:ci", Action: "candidate"},
	}
	sp.mu.Unlock()

	ghBody := []byte(`{"action":"opened","repository":{"full_name":"Tdcle/collie"},"issue":{"number":7,"title":"Fix webhook"},"sender":{"login":"alice"}}`)

	// 1. Valid HMAC without ?key= succeeds.
	req := httptest.NewRequest("POST", "/webhook/github", bytes.NewReader(ghBody))
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-GitHub-Delivery", "deliv-1")
	req.Header.Set("X-Hub-Signature-256", signGitHubPayload(ghSecret, ghBody))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("valid HMAC status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp["trigger"] == nil || resp["action"] != "respond" {
		t.Fatalf("unexpected valid HMAC response: %s", rec.Body.String())
	}

	// 2. Duplicate delivery with valid HMAC returns duplicate=true.
	reqDup := httptest.NewRequest("POST", "/webhook/github", bytes.NewReader(ghBody))
	reqDup.Header.Set("X-GitHub-Event", "issues")
	reqDup.Header.Set("X-GitHub-Delivery", "deliv-1")
	reqDup.Header.Set("X-Hub-Signature-256", signGitHubPayload(ghSecret, ghBody))
	recDup := httptest.NewRecorder()
	mux.ServeHTTP(recDup, reqDup)
	if recDup.Code != 202 {
		t.Fatalf("dup HMAC status = %d, body = %s", recDup.Code, recDup.Body.String())
	}
	resp = nil
	_ = json.Unmarshal(recDup.Body.Bytes(), &resp)
	if resp["duplicate"] != true {
		t.Fatalf("expected duplicate=true, got %s", recDup.Body.String())
	}

	// 3. Invalid HMAC fails with 401 even when valid ?key= is present.
	reqBadSig := httptest.NewRequest("POST", "/webhook/github?key="+s.hookKey(), bytes.NewReader(ghBody))
	reqBadSig.Header.Set("X-GitHub-Event", "issues")
	reqBadSig.Header.Set("X-GitHub-Delivery", "deliv-2")
	reqBadSig.Header.Set("X-Hub-Signature-256", signGitHubPayload("wrong-secret", ghBody))
	recBadSig := httptest.NewRecorder()
	mux.ServeHTTP(recBadSig, reqBadSig)
	if recBadSig.Code != 401 {
		t.Fatalf("invalid HMAC status = %d, want 401 (body=%s)", recBadSig.Code, recBadSig.Body.String())
	}

	// 4. Missing X-Hub-Signature-256 fails with 401 when secret is configured.
	reqNoSig := httptest.NewRequest("POST", "/webhook/github?key="+s.hookKey(), bytes.NewReader(ghBody))
	reqNoSig.Header.Set("X-GitHub-Event", "issues")
	reqNoSig.Header.Set("X-GitHub-Delivery", "deliv-3")
	recNoSig := httptest.NewRecorder()
	mux.ServeHTTP(recNoSig, reqNoSig)
	if recNoSig.Code != 401 {
		t.Fatalf("missing HMAC status = %d, want 401 (body=%s)", recNoSig.Code, recNoSig.Body.String())
	}

	// 5. Source without secret falls back to ?key= auth.
	ciBody := []byte(`{"text":"build green","id":"ci-1"}`)
	reqCIUnauth := httptest.NewRequest("POST", "/webhook/ci?key=wrong", bytes.NewReader(ciBody))
	recCIUnauth := httptest.NewRecorder()
	mux.ServeHTTP(recCIUnauth, reqCIUnauth)
	if recCIUnauth.Code != 401 {
		t.Fatalf("ci bad key status = %d, want 401", recCIUnauth.Code)
	}

	reqCIOK := httptest.NewRequest("POST", "/webhook/ci?key="+s.hookKey(), bytes.NewReader(ciBody))
	recCIOK := httptest.NewRecorder()
	mux.ServeHTTP(recCIOK, reqCIOK)
	if recCIOK.Code != 202 {
		t.Fatalf("ci valid key status = %d, want 202 (body=%s)", recCIOK.Code, recCIOK.Body.String())
	}
}

func TestTriggerKeyMigrationDedupAndPersistentIdempotency(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "legacy-herd.db")

	// Seed a legacy triggers table WITHOUT the `key` column and WITH duplicate non-empty keys.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE triggers (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL,
		                       status TEXT NOT NULL, source TEXT NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
		INSERT INTO triggers(id,n,at,status,source,thread,data) VALUES
		  ('t1', 1, 100, 'delivered', 'webhook:github', 'gh:1', '{"id":"t1","source":"webhook:github","thread":"gh:1","key":"dup-key","status":"delivered"}'),
		  ('t2', 2, 200, 'delivered', 'webhook:github', 'gh:1', '{"id":"t2","source":"webhook:github","thread":"gh:1","key":"dup-key","status":"delivered"}'),
		  ('t3', 3, 300, 'delivered', 'webhook:github', 'gh:1', '{"id":"t3","source":"webhook:github","thread":"gh:1","key":"","status":"delivered"}'),
		  ('t4', 4, 400, 'delivered', 'webhook:github', 'gh:1', '{"id":"t4","source":"webhook:github","thread":"gh:1","status":"delivered"}');
	`)
	if err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	rawDB.Close()

	// openDB must migrate safely without failing on duplicate keys.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB legacy migration failed: %v", err)
	}
	defer db.Close()

	var k1, k2, d2 string
	if err := db.QueryRow(`SELECT key FROM triggers WHERE id='t1'`).Scan(&k1); err != nil || k1 != "dup-key" {
		t.Fatalf("earliest row t1 key = %q (err=%v), want dup-key", k1, err)
	}
	if err := db.QueryRow(`SELECT key, data FROM triggers WHERE id='t2'`).Scan(&k2, &d2); err != nil || k2 != "" {
		t.Fatalf("duplicate row t2 key = %q (err=%v), want empty", k2, err)
	}
	if bytes.Contains([]byte(d2), []byte(`"dup-key"`)) {
		t.Fatalf("duplicate row t2 data still contains dup-key: %s", d2)
	}

	// Partial unique index must reject another row with the same non-empty key,
	// while still allowing empty keys.
	if _, err := db.Exec(`INSERT INTO triggers(id,n,at,status,source,thread,key,data) VALUES('t5',5,500,'queued','webhook:github','gh:1','dup-key','{}')`); err == nil {
		t.Fatalf("expected UNIQUE constraint error for duplicate non-empty trigger key")
	}
	if _, err := db.Exec(`INSERT INTO triggers(id,n,at,status,source,thread,key,data) VALUES('t6',6,600,'queued','webhook:github','gh:1','','{}')`); err != nil {
		t.Fatalf("empty key insert should succeed: %v", err)
	}

	// Verify persistent idempotency across >400 triggers AND across restart.
	st, err := loadState(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sp := &Super{db: db, st: st, subs: map[chan struct{}]bool{}}
	sp.st.Seq = 10

	first := sp.Ingest("webhook:github", "gh:99", "alice", "event 1", "persist-key-1", "", "")
	if first == nil {
		t.Fatalf("expected first ingest to succeed")
	}
	// Ingest 450 unrelated triggers to push persist-key-1 beyond the old 400-item scan window.
	for i := 0; i < 450; i++ {
		if tr := sp.Ingest("webhook:github", "gh:99", "alice", fmt.Sprintf("noise %d", i), fmt.Sprintf("noise-%d", i), "", ""); tr == nil {
			t.Fatalf("noise %d unexpectedly deduplicated", i)
		}
	}
	sp.mu.Lock()
	if err := sp.saveLocked(); err != nil {
		sp.mu.Unlock()
		t.Fatal(err)
	}
	sp.mu.Unlock()

	// Duplicate in same process (>400 triggers later) must be rejected.
	if dup := sp.Ingest("webhook:github", "gh:99", "alice", "event 1 replay", "persist-key-1", "", ""); dup != nil {
		t.Fatalf("expected duplicate >400 triggers later to return nil, got %+v", dup)
	}

	// Simulate restart with fresh state loaded from DB (and even if in-memory Triggers were empty).
	st2, err := loadState(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st2.Triggers = nil // simulate evicted from in-memory window
	sp2 := &Super{db: db, st: st2, subs: map[chan struct{}]bool{}}
	if dup := sp2.Ingest("webhook:github", "gh:99", "alice", "event 1 after restart", "persist-key-1", "", ""); dup != nil {
		t.Fatalf("expected duplicate after restart to return nil, got %+v", dup)
	}
	if dupLegacy := sp2.Ingest("webhook:github", "gh:1", "alice", "legacy replay", "dup-key", "", ""); dupLegacy != nil {
		t.Fatalf("expected legacy migrated key to deduplicate after restart, got %+v", dupLegacy)
	}
}

func TestPolicyObservePersistsWithoutWakingRouter(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/super/settings", s.superSaveSettings)
	mux.HandleFunc("POST /webhook/{source}", s.webhook)

	// Save an observe policy through the settings API to verify whitelist acceptance.
	setBody := []byte(`{"policies":[{"source":"webhook:github","action":"observe"}]}`)
	reqSet := httptest.NewRequest("POST", "/api/super/settings", bytes.NewReader(setBody))
	recSet := httptest.NewRecorder()
	mux.ServeHTTP(recSet, reqSet)
	if recSet.Code != 200 {
		t.Fatalf("save observe policy status = %d, body = %s", recSet.Code, recSet.Body.String())
	}

	wake := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.engineWake = wake
	sp.mu.Unlock()

	ghBody := []byte(`{"action":"opened","repository":{"full_name":"Tdcle/collie"},"issue":{"number":9,"title":"Observe me"},"sender":{"login":"bob"}}`)
	req := httptest.NewRequest("POST", "/webhook/github?key="+s.hookKey(), bytes.NewReader(ghBody))
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-GitHub-Delivery", "obs-1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("observe webhook status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["action"] != "observe" || resp["status"] != "observed" {
		t.Fatalf("expected action=observe status=observed, got %s", rec.Body.String())
	}
	trigID, _ := resp["trigger"].(string)
	if trigID == "" {
		t.Fatalf("expected non-empty trigger id, got %s", rec.Body.String())
	}

	// Verify persisted in SQLite with status='observed'.
	var dbStatus string
	if err := sp.db.QueryRow(`SELECT status FROM triggers WHERE id=?`, trigID).Scan(&dbStatus); err != nil {
		t.Fatalf("query observed trigger from db: %v", err)
	}
	if dbStatus != "observed" {
		t.Fatalf("db status = %q, want observed", dbStatus)
	}

	// Verify Router/engine is NOT woken and trigger is NOT queued for Router delivery.
	select {
	case <-wake:
		t.Fatalf("observe trigger must not wake engine/router")
	default:
	}
	sp.mu.Lock()
	sp.routeQueuedTriggersLocked()
	var queued []*Trigger
	for _, tr := range sp.st.Triggers {
		if tr.Status == "queued" {
			queued = append(queued, tr)
		}
	}
	sp.mu.Unlock()
	if len(queued) != 0 {
		t.Fatalf("observe trigger must not be queued for router delivery, got %+v", queued)
	}
}
