package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRouterSyncTreeRoundTrip(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	os.MkdirAll(filepath.Join(src, "memory", "notes"), 0o700)
	os.MkdirAll(filepath.Join(src, ".claude"), 0o700)
	os.WriteFile(filepath.Join(src, "ROUTER.md"), []byte("# Router\n"), 0o600)
	os.WriteFile(filepath.Join(src, ".claude", "settings.json"), []byte(`{"permissions":{}}`), 0o600)
	os.WriteFile(filepath.Join(src, "memory", "instructions.md"), []byte("prefer codex\n"), 0o600)
	os.WriteFile(filepath.Join(src, "memory", "notes", "index.md"), []byte("- win.md\n"), 0o600)

	items, err := scanTree(src, routerSyncFilter(nil), routerProjectRel)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "state")
	if len(items) != 4 {
		t.Fatalf("collectRouterTree items = %d, want 4", len(items))
	}
	// Unsafe traversal items must be ignored by applyRouterTree.
	items = append(items, routerSyncItem{Path: "../outside.txt", Text: "bad"})
	if e := applyManifest(dst, state, manifest("hub", items, nil), routerSyncFilter(nil), false); e == nil {
		t.Fatal("accepted traversal")
	}
	items = items[:len(items)-1]
	if err := applyManifest(dst, state, manifest("hub", items, nil), routerSyncFilter(nil), false); err != nil {
		t.Fatalf("applyRouterTree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "..", "outside.txt")); err == nil {
		t.Fatalf("path traversal should have been rejected")
	}
	got, err := os.ReadFile(filepath.Join(dst, "memory", "instructions.md"))
	if err != nil || string(got) != "prefer codex\n" {
		t.Fatalf("instructions.md = %q, err=%v", string(got), err)
	}

	// Pulling editable files back skips ROUTER.md and memory/messages.md.
	os.WriteFile(filepath.Join(dst, "memory", "messages.md"), []byte("generated"), 0o600)
	os.WriteFile(filepath.Join(dst, "memory", "instructions.md"), []byte("updated on node\n"), 0o600)
	pulled, err := scanTree(dst, routerEditableRel, routerProjectRel)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range pulled {
		if it.Path == "ROUTER.md" || it.Path == "memory/messages.md" {
			t.Fatalf("unexpected non-editable path in pull: %s", it.Path)
		}
	}
	if err := applyManifest(src, state, manifest("node", pulled, nil), routerEditableRel, false); err != nil {
		t.Fatalf("applyRouterTree pull: %v", err)
	}
	got2, _ := os.ReadFile(filepath.Join(src, "memory", "instructions.md"))
	if string(got2) != "updated on node\n" {
		t.Fatalf("pulled instructions.md = %q", string(got2))
	}
}

func TestIsHTTPSReqForwardedProto(t *testing.T) {
	r := httptest.NewRequest("GET", "http://101.200.80.58/api/devices", nil)
	if isHTTPSReq(r) {
		t.Fatalf("plain HTTP request should not be HTTPS")
	}
	r.Header.Set("X-Forwarded-Proto", "https, http")
	if !isHTTPSReq(r) {
		t.Fatalf("X-Forwarded-Proto: https should be detected as HTTPS")
	}
}

func TestWorkerFastFailureDetection(t *testing.T) {
	claudeScreen := "❯ [collie] 1 new event\n\n● API Error: 402 Insufficient Balance (request_id: e5212276)\n\n✻ Crunched for 0s\n❯ "
	gotStop := agentStopLine(claudeScreen, "(no output captured)")
	if gotStop != "API Error: 402 Insufficient Balance (request_id: e5212276)" {
		t.Fatalf("agentStopLine 402 = %q", gotStop)
	}

	codexCrash := "(base) PS C:\\Users\\26422> codex -m gpt-6-astra\nError loading config.toml: unknown variant `default`, expected `fast` or `flex`\nin `service_tier`\n(base) PS C:\\Users\\26422>"
	gotDeath := deathReason(codexCrash)
	if gotDeath != "Error loading config.toml: unknown variant `default`, expected `fast` or `flex` in `service_tier`" {
		t.Fatalf("deathReason = %q", gotDeath)
	}

	res, err := runLocalShellCommand(t.Context(), t.TempDir(), "", "echo hello-exec", 10)
	if err != nil || res.ExitCode != 0 || res.Output == "" {
		t.Fatalf("runLocalShellCommand = %+v, err=%v", res, err)
	}
}

func TestSyncCompletenessAndConflict(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	if _, e := scanTree(filepath.Join(src, "missing"), nil, nil); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if files, e := scanTree(src, nil, nil); e != nil || files == nil || len(files) != 0 {
		t.Fatal(files, e)
	}
	p := filepath.Join(src, "a")
	os.WriteFile(p, make([]byte, syncFileLimit+1), 0600)
	if files, e := scanTree(src, nil, nil); e == nil || files != nil {
		t.Fatal("partial collection")
	}
	files := []routerSyncItem{{"a", "base"}, {"b", "second"}}
	apply := func(m treeManifest) error { return applyManifest(dst, state, m, nil, false) }
	if e := apply(manifest("node", files, nil)); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(dst, "b"), []byte("hub"), 0600)
	files[1].Text = "node"
	if e := apply(manifest("node", files[1:], hashes{"a": hashToken("base")})); e == nil {
		t.Fatal("missing conflict")
	}
	copies, _ := filepath.Glob(filepath.Join(filepath.Dir(state), "conflicts", "*"))
	if len(copies) != 1 {
		t.Fatal(copies)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a")); string(b) != "base" {
		t.Fatal("partial delete")
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "b")); string(b) != "hub" {
		t.Fatal("local edit overwritten")
	}
	big := manifest("node", []routerSyncItem{{"a", strings.Repeat("x", syncFileLimit)}, {"b", strings.Repeat("y", syncFileLimit)}}, nil)
	raw, _ := json.Marshal(big)
	var recv treeManifest
	if e := decodeSync(bytes.NewReader(raw[:len(raw)-1]), &recv); e == nil {
		t.Fatal("disconnect accepted")
	}
	if e := decodeSync(bytes.NewReader(raw), &recv); e != nil || recv.validate("node", nil) != nil {
		t.Fatal(e)
	}
	recv.Files = recv.Files[:1]
	if e := apply(recv); e == nil {
		t.Fatal("accepted partial manifest")
	}
}
