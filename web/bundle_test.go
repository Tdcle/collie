package web

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBundleFSAssemblesAppJSAndAppCSS(t *testing.T) {
	js := AppJS()
	if !bytes.HasPrefix(js, []byte(AppJSHeader)) {
		t.Fatalf("app.js missing AppJSHeader prefix")
	}
	if !bytes.HasSuffix(js, []byte(AppJSFooter)) {
		t.Fatalf("app.js missing AppJSFooter suffix")
	}
	if len(js) < 100_000 {
		t.Fatalf("app.js unexpectedly small: %d bytes", len(js))
	}

	css := AppCSS()
	if len(css) < 50_000 {
		t.Fatalf("app.css unexpectedly small: %d bytes", len(css))
	}
	if !bytes.Contains(css, []byte("--bg:")) {
		t.Fatalf("app.css missing Alpine Slate root tokens")
	}

	// ReadFile returns an isolated copy (mutating caller slice must not corrupt cache).
	jsCopy, err := FS.ReadFile("app.js")
	if err != nil {
		t.Fatalf("FS.ReadFile(app.js): %v", err)
	}
	jsCopy[0] = 'X'
	if bytes.Equal(AppJS(), jsCopy) {
		t.Fatal("FS.ReadFile returned uncopied backing buffer")
	}
}

func TestBundleFSAllEmbeddedModulesRegistered(t *testing.T) {
	checkDir := func(dir string, registered []string) {
		entries, err := fs.ReadDir(rawFS, dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		var onDisk []string
		for _, e := range entries {
			if !e.IsDir() {
				onDisk = append(onDisk, dir+"/"+e.Name())
			}
		}
		slices.Sort(onDisk)
		want := slices.Clone(registered)
		slices.Sort(want)
		if !slices.Equal(onDisk, want) {
			t.Fatalf("%s modules mismatch:\n  on disk:    %v\n  registered: %v", dir, onDisk, want)
		}
	}
	checkDir("js", AppJSFiles)
	checkDir("css", AppCSSFiles)
}

func TestBundleFSVirtualDirectoryAndHTTPServing(t *testing.T) {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[e.Name()] = true
	}
	for _, want := range []string{"app.js", "app.css", "index.html", "quota.js"} {
		if !names[want] {
			t.Errorf("ReadDir(.) missing %q", want)
		}
	}

	// WalkDir (used by server.go webBuild fingerprinting) must succeed and visit app.js & app.css.
	seen := map[string]bool{}
	err = fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		seen[p] = true
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if !seen["app.js"] || !seen["app.css"] {
		t.Fatalf("WalkDir missed virtual bundles: app.js=%v app.css=%v", seen["app.js"], seen["app.css"])
	}

	// Serve via http.FileServerFS and verify 200 + Range (206).
	h := http.FileServerFS(FS)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/app.js", nil))
	if rec.Code != 200 || rec.Body.Len() != len(AppJS()) {
		t.Fatalf("GET /app.js = %d (%d bytes), want 200 (%d bytes)", rec.Code, rec.Body.Len(), len(AppJS()))
	}

	req := httptest.NewRequest("GET", "/app.css", nil)
	req.Header.Set("Range", "bytes=0-31")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 32 {
		t.Fatalf("Range GET /app.css = %d (%d bytes), want 206 (32 bytes)", rec.Code, rec.Body.Len())
	}
}

func TestAssembledAppJSNodeSyntaxCheck(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not in PATH; skipping JS syntax check")
	}
	tmp := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmp, AppJS(), 0600); err != nil {
		t.Fatalf("write temp app.js: %v", err)
	}
	if out, err := exec.Command(node, "--check", tmp).CombinedOutput(); err != nil {
		t.Fatalf("node --check app.js failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
}
