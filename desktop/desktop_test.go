package main

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.URL != "http://127.0.0.1:17788" {
		t.Fatalf("unexpected default URL: %q", cfg.URL)
	}
	if cfg.Width != 0 || cfg.Height != 0 {
		t.Fatalf("expected unset default size (0x0), got %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.X != unsetCoord || cfg.Y != unsetCoord {
		t.Fatalf("expected unset coordinates, got (%d,%d)", cfg.X, cfg.Y)
	}
	if cfg.Maximized {
		t.Fatalf("expected Maximized=false by default")
	}
}

func TestConfigLoadSavePersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CollieDesktop", "config.json")

	// Missing file returns default (unset size/coords) without error.
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig missing file failed: %v", err)
	}
	if cfg.URL != defaultURL || cfg.Width != 0 || cfg.Height != 0 || cfg.X != unsetCoord || cfg.Y != unsetCoord {
		t.Fatalf("unexpected missing-file config: %+v", cfg)
	}

	want := Config{
		URL:       "http://127.0.0.1:18899/app",
		X:         120,
		Y:         80,
		Width:     1440,
		Height:    900,
		Maximized: true,
	}
	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig round-trip failed: %v", err)
	}
	if got != want {
		t.Fatalf("round-trip mismatch:\n got: %+v\nwant: %+v", got, want)
	}

	// Malformed JSON returns an error.
	if err := os.WriteFile(path, []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected error for malformed JSON")
	}

	// Invalid URL scheme returns an error.
	if err := os.WriteFile(path, []byte(`{"url":"file:///c:/windows/win.ini"}`), 0o644); err != nil {
		t.Fatalf("write bad url failed: %v", err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected error for non-http URL in config")
	}

	// Empty URL falls back to defaultURL; out-of-range dimensions stay 0 so ResolveWindowBounds picks monitor-proportional size.
	if err := os.WriteFile(path, []byte(`{"url":"","width":900,"height":600}`), 0o644); err != nil {
		t.Fatalf("write empty url: %v", err)
	}
	gotEmpty, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig empty url failed: %v", err)
	}
	if gotEmpty.URL != defaultURL || gotEmpty.Width != 900 || gotEmpty.Height != 600 || gotEmpty.X != unsetCoord {
		t.Fatalf("unexpected empty-url config: %+v", gotEmpty)
	}

	if err := os.WriteFile(path, []byte(`{"url":"http://127.0.0.1:17788","width":100,"height":99999}`), 0o644); err != nil {
		t.Fatalf("write invalid size: %v", err)
	}
	gotBadSize, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig invalid size failed: %v", err)
	}
	if gotBadSize.Width != 0 || gotBadSize.Height != 0 {
		t.Fatalf("expected invalid dimensions reset to 0, got %dx%d", gotBadSize.Width, gotBadSize.Height)
	}
}

func TestValidateURLAndOrigin(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:17788",
		"https://collie.example.com/chat?x=1",
		"  http://localhost:8080/  ",
	}
	for _, raw := range valid {
		if _, err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q) unexpectedly failed: %v", raw, err)
		}
		if !IsExternalWebURL(raw) {
			t.Errorf("IsExternalWebURL(%q) expected true", raw)
		}
	}

	invalid := []string{
		"",
		"   ",
		"ftp://example.com",
		"javascript:alert(1)",
		"file:///C:/foo",
		"http://",
		"https:///path-only",
		"127.0.0.1:17788",
	}
	for _, raw := range invalid {
		if _, err := ValidateURL(raw); err == nil {
			t.Errorf("ValidateURL(%q) expected error", raw)
		}
		if IsExternalWebURL(raw) {
			t.Errorf("IsExternalWebURL(%q) expected false", raw)
		}
	}

	if !SameOrigin("http://127.0.0.1:17788", "http://127.0.0.1:17788/sessions/1") {
		t.Error("expected same origin with path")
	}
	if !SameOrigin("http://example.com", "http://EXAMPLE.COM:80/foo") {
		t.Error("expected same origin with default http port")
	}
	if !SameOrigin("https://example.com/a", "https://example.com:443/b") {
		t.Error("expected same origin with default https port")
	}
	if SameOrigin("http://127.0.0.1:17788", "http://127.0.0.1:17789") {
		t.Error("expected different origin for different port")
	}
	if SameOrigin("http://127.0.0.1:17788", "https://127.0.0.1:17788") {
		t.Error("expected different origin for different scheme")
	}
	if SameOrigin("http://127.0.0.1:17788", "https://github.com/Tdcle/collie") {
		t.Error("expected different origin for external host")
	}
}

func TestResolveNewWindowURL(t *testing.T) {
	wantOpen := []struct {
		raw  string
		want string
	}{
		{"http://127.0.0.1:17788", "http://127.0.0.1:17788"},
		{"http://127.0.0.1:17788/#/eval", "http://127.0.0.1:17788/#/eval"},
		{"http://127.0.0.1:17788/sessions/1?tab=log", "http://127.0.0.1:17788/sessions/1?tab=log"},
		{"  http://127.0.0.1:17788/chat  ", "http://127.0.0.1:17788/chat"},
		{"https://github.com/Tdcle/collie", "https://github.com/Tdcle/collie"},
		{"http://localhost:8080/docs", "http://localhost:8080/docs"},
	}
	for _, tc := range wantOpen {
		got, ok := ResolveNewWindowURL(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ResolveNewWindowURL(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	wantBlock := []string{
		"",
		"   ",
		"about:blank",
		"javascript:alert(1)",
		"file:///C:/Windows/win.ini",
		"ftp://example.com",
		"mailto:test@example.com",
		"data:text/html,hi",
		"http://",
	}
	for _, raw := range wantBlock {
		if got, ok := ResolveNewWindowURL(raw); ok || got != "" {
			t.Errorf("ResolveNewWindowURL(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
		}
	}
}

func TestEmbeddedICOValidity(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("assets", "collie.ico"))
	if err != nil {
		t.Fatalf("read assets/collie.ico: %v", err)
	}
	entries, err := ParseICOEntries(data)
	if err != nil {
		t.Fatalf("ParseICOEntries failed: %v", err)
	}
	wantSizes := map[int]bool{16: false, 32: false, 48: false, 256: false}
	for _, e := range entries {
		cfg, err := png.DecodeConfig(bytes.NewReader(e.Data))
		if err != nil {
			t.Fatalf("entry %dx%d is not valid PNG: %v", e.Width, e.Height, err)
		}
		if cfg.Width != e.Width || cfg.Height != e.Height {
			t.Fatalf("ICO entry dimension mismatch: dir=%dx%d png=%dx%d", e.Width, e.Height, cfg.Width, cfg.Height)
		}
		if _, ok := wantSizes[e.Width]; ok {
			wantSizes[e.Width] = true
		}
	}
	for sz, found := range wantSizes {
		if !found {
			t.Fatalf("missing expected ICO frame %dx%d", sz, sz)
		}
	}

	selected, err := SelectICOEntry(entries, 24)
	if err != nil {
		t.Fatalf("SelectICOEntry(24) failed: %v", err)
	}
	if selected.Width != 32 {
		t.Fatalf("expected 32px frame for target 24px, got %d", selected.Width)
	}
}

func TestResolveWindowBounds(t *testing.T) {
	primary := WorkArea{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	hiDPI := WorkArea{Left: 0, Top: 0, Right: 2560, Bottom: 1540}
	secondary := WorkArea{Left: 1920, Top: 0, Right: 3840, Bottom: 1040}

	// Unset coordinates/size scale to ~82% x 86% of primary work area and center.
	x, y, w, h, centered := ResolveWindowBounds(DefaultConfig(), []WorkArea{primary})
	if !centered {
		t.Fatal("expected unset coordinates to center")
	}
	if x != 173 || y != 73 || w != 1574 || h != 894 {
		t.Fatalf("unexpected 1920x1040 centered bounds: (%d,%d) %dx%d", x, y, w, h)
	}

	// High-DPI 2560x1540 work area scales up accordingly.
	x, y, w, h, centered = ResolveWindowBounds(DefaultConfig(), []WorkArea{hiDPI})
	if !centered || w != 2099 || h != 1324 || x != 230 || y != 108 {
		t.Fatalf("unexpected 2560x1540 centered bounds: (%d,%d) %dx%d centered=%v", x, y, w, h, centered)
	}

	// Saved user custom bounds (e.g. 1932x1300) are preserved verbatim.
	cfgCustom := Config{URL: defaultURL, X: 315, Y: 150, Width: 1932, Height: 1300}
	x, y, w, h, centered = ResolveWindowBounds(cfgCustom, []WorkArea{hiDPI})
	if centered || x != 315 || y != 150 || w != 1932 || h != 1300 {
		t.Fatalf("expected custom bounds preserved, got (%d,%d) %dx%d centered=%v", x, y, w, h, centered)
	}

	// No monitor info falls back to defaultWidth x defaultHeight.
	_, _, w, h, centered = ResolveWindowBounds(DefaultConfig(), nil)
	if !centered || w != defaultWidth || h != defaultHeight {
		t.Fatalf("unexpected no-monitor fallback: %dx%d centered=%v", w, h, centered)
	}

	// Explicit (0,0) restores cleanly.
	cfgZero := Config{URL: defaultURL, X: 0, Y: 0, Width: 1000, Height: 700}
	x, y, w, h, centered = ResolveWindowBounds(cfgZero, []WorkArea{primary})
	if centered || x != 0 || y != 0 || w != 1000 || h != 700 {
		t.Fatalf("expected (0,0) restore, got (%d,%d) %dx%d centered=%v", x, y, w, h, centered)
	}

	// Window on connected secondary monitor restores.
	cfgSec := Config{URL: defaultURL, X: 2100, Y: 100, Width: 1200, Height: 800}
	x, y, _, _, centered = ResolveWindowBounds(cfgSec, []WorkArea{primary, secondary})
	if centered || x != 2100 || y != 100 {
		t.Fatalf("expected secondary monitor restore, got (%d,%d) centered=%v", x, y, centered)
	}

	// After secondary monitor disconnects, window recenters on primary.
	x, y, _, _, centered = ResolveWindowBounds(cfgSec, []WorkArea{primary})
	if !centered || x < 0 || y < 0 {
		t.Fatalf("expected recenter after disconnect, got (%d,%d) centered=%v", x, y, centered)
	}

	// Small 1024x680 monitor scales proportionally and stays within work area margin.
	small := WorkArea{Left: 0, Top: 0, Right: 1024, Bottom: 680}
	_, _, w, h, centered = ResolveWindowBounds(Config{X: 0, Y: 0, Width: 100, Height: 100}, []WorkArea{small})
	if w != 840 || h != 585 || centered {
		t.Fatalf("unexpected small-monitor fallback bounds: %dx%d centered=%v", w, h, centered)
	}
	_, _, w, h, centered = ResolveWindowBounds(Config{X: unsetCoord, Y: unsetCoord, Width: 100, Height: 100}, []WorkArea{small})
	if !centered || w != 840 || h != 585 {
		t.Fatalf("expected proportional centered bounds on small monitor, got %dx%d centered=%v", w, h, centered)
	}
}

func TestBuildWaitingHTML(t *testing.T) {
	htmlOut := BuildWaitingHTML(`http://127.0.0.1:17788/?a=1&b=<script>`, `连接失败 "retry"`)
	for _, needle := range []string{
		"prefers-color-scheme: dark",
		"#fcfcfd",
		"#0d1016",
		"#2859e5",
		"正在连接 Collie",
		"每 1.5 秒自动重连",
		"&lt;script&gt;",
		"&#34;retry&#34;",
	} {
		if !strings.Contains(htmlOut, needle) {
			t.Errorf("waiting HTML missing %q", needle)
		}
	}
	if strings.Contains(htmlOut, "<script>") {
		t.Error("waiting HTML must escape injected script tag")
	}
}

func TestProbeURL(t *testing.T) {
	client := NewProbeClient(probeTimeout)

	for _, code := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if code == http.StatusFound {
				w.Header().Set("Location", "http://127.0.0.1:1/never-follow")
			}
			w.WriteHeader(code)
		}))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		ok := ProbeURL(ctx, srv.URL, client)
		cancel()
		srv.Close()
		if !ok {
			t.Errorf("ProbeURL expected true for HTTP %d", code)
		}
	}

	// Closed local server must return false quickly.
	srv := httptest.NewServer(http.NewServeMux())
	closedURL := srv.URL
	srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	ok := ProbeURL(ctx, closedURL, client)
	cancel()
	if ok {
		t.Error("ProbeURL expected false for closed server")
	}
}
