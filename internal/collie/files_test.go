package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hashicorp/yamux"
)

func TestVideoOriginalAcrossHub(t *testing.T) {
	node := &Server{home: t.TempDir(), node: true}
	name := "视频 +样本.MP4"
	p := filepath.Join(node.home, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("end"), fileArtifactMax+1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	expected := sha256.New()
	size, err := io.Copy(expected, src)
	src.Close()
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{}, 1)
	left, right := net.Pipe()
	nodeTunnel, err := yamux.Server(left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nodeTunnel.Close()
	hubTunnel, err := yamux.Client(right, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hubTunnel.Close()
	ns := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.ContentLength > 0 {
			t.Error("hub forwarded browser credentials or form body")
		}
		node.readFile(w, r)
		done <- struct{}{}
	})}
	go ns.Serve(nodeTunnel)
	defer ns.Close()
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return hubTunnel.Open()
	}}
	defer tr.CloseIdleConnections()
	hub := &Server{home: t.TempDir(), token: "test-only", web: fstest.MapFS{}}
	hub.fleet = newFleet("hub", hub.home)
	hub.fleet.attach(&Machine{ID: "win", Online: true, client: &http.Client{Transport: tr}})
	hs := httptest.NewServer(hub.Routes())
	defer hs.Close()
	link := hs.URL + "/api/file?download=1&path=" + url.QueryEscape("~/"+name)
	resp, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated GET: %d", resp.StatusCode)
	}
	for _, mode := range []string{"fallback", "explicit", "remote-form", "cancel-fallback", "cancel-explicit"} {
		t.Run(mode, func(t *testing.T) {
			u := link
			if mode == "explicit" || mode == "cancel-explicit" {
				u += "&machine=win"
			}
			req, err := http.NewRequest("GET", u, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: cookieName, Value: hub.token})
			var resp *http.Response
			if mode == "remote-form" {
				resp, err = http.PostForm(hs.URL+"/api/file/download", url.Values{"token": {hub.token}, "machine": {"win"}, "path": {"~/" + name}})
			} else {
				resp, err = http.DefaultClient.Do(req)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if strings.HasSuffix(mode, "fallback") {
				if resp.StatusCode != 404 {
					t.Fatalf("unbound file leaked from node: %d", resp.StatusCode)
				}
				return
			}
			_, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
			if resp.StatusCode != 200 || resp.ContentLength != size || err != nil || params["filename"] != name {
				t.Fatalf("download: %d length=%d disposition=%v", resp.StatusCode, resp.ContentLength, params)
			}
			if strings.HasPrefix(mode, "cancel-") {
				resp.Body.Close()
			} else {
				h := sha256.New()
				n, err := io.Copy(h, resp.Body)
				if err != nil || n != size || !bytes.Equal(h.Sum(nil), expected.Sum(nil)) {
					t.Fatalf("corrupt download: %d, %v", n, err)
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("node file stream still open")
			}
		})
	}
	if err := os.Rename(p, p+".zip"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	node.readFile(rec, httptest.NewRequest("GET", "/api/file?download=1&path="+url.QueryEscape("~/"+name+".zip"), nil))
	if rec.Code != 413 {
		t.Fatalf("oversized archive: %d", rec.Code)
	}
}

func TestReadFileHTMLSandboxAndAttachmentDisposition(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{home: dir}

	htmlFile := filepath.Join(dir, "实验报告.html")
	if err := os.WriteFile(htmlFile, []byte("<!doctype html><h1>SFD-Net 实验报告</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	txtFile := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txtFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. ?as=html on .html serves text/html inside strict CSP sandbox:
	req := httptest.NewRequest(http.MethodGet, "/api/file?as=html&path="+htmlFile, nil)
	rec := httptest.NewRecorder()
	srv.readFile(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 for .html?as=html, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected text/html content-type, got %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != htmlSandboxCSP {
		t.Fatalf("expected strict sandbox CSP %q, got %q", htmlSandboxCSP, csp)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != "" {
		t.Fatalf("expected no Content-Disposition for ?as=html, got %q", cd)
	}

	// 2. ?as=html on non-html file is rejected with 400:
	req2 := httptest.NewRequest(http.MethodGet, "/api/file?as=html&path="+txtFile, nil)
	rec2 := httptest.NewRecorder()
	srv.readFile(rec2, req2)
	if rec2.Code != 400 {
		t.Fatalf("expected 400 for non-html ?as=html, got %d", rec2.Code)
	}

	// 3. ?download=1 sets RFC 5987 UTF-8 filename* disposition and Content-Length:
	req3 := httptest.NewRequest(http.MethodGet, "/api/file?download=1&path="+htmlFile, nil)
	rec3 := httptest.NewRecorder()
	srv.readFile(rec3, req3)
	if rec3.Code != 200 {
		t.Fatalf("expected 200 for ?download=1, got %d", rec3.Code)
	}
	cd := rec3.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "filename*=UTF-8''") || !strings.Contains(cd, ".html") {
		t.Fatalf("expected RFC 5987 Content-Disposition, got %q", cd)
	}

	// 4. Windows path handling in isHTMLPath & attachmentDisposition:
	if !isHTMLPath(`C:\Users\26422\SFD-Net 2\report.htm`) {
		t.Fatal("expected Windows .htm path to match isHTMLPath")
	}
	winDisp := attachmentDisposition(`C:\Users\26422\SFD-Net 2\对比结果.csv`)
	if !strings.Contains(winDisp, `filename*=UTF-8''%E5%AF%B9%E6%AF%94%E7%BB%93%E6%9E%9C.csv`) || strings.Contains(winDisp, "SFD-Net") {
		t.Fatalf("expected Windows path basename extraction in attachmentDisposition, got %q", winDisp)
	}
}

func TestFileTargetAndSlice(t *testing.T) {
	t.Parallel()
	s := &Server{home: t.TempDir()}
	read := func(p, q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.readFile(rec, httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(p)+q, nil))
		return rec
	}
	name := filepath.Join(s.home, "long.md")
	if err := os.WriteFile(name, []byte(strings.Repeat("a", 1000000)), 0600); err != nil {
		t.Fatal(err)
	}
	meta := read(name, "&meta=1")
	if meta.Code != 200 || !strings.Contains(meta.Body.String(), `"size":1000000`) {
		t.Fatal(meta.Body)
	}
	if got := read(name, "&limit=64&offset=99"); got.Code != 200 || got.Body.Len() != 64 {
		t.Fatal(got.Code, got.Body.Len())
	}
	if got := read(name, "&version=old"); got.Code != 409 {
		t.Fatal(got.Code)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if read(outside, "&project_root="+url.QueryEscape(filepath.Dir(outside))).Code != 403 || read(outside, "&direct=1").Code != 200 {
		t.Fatal("owner scope")
	}
	link := filepath.Join(s.home, "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip(err)
	}
	for _, mode := range []string{"&meta=1", "&download=1", "&as=image", ""} {
		if got := read(link, mode); got.Code != 403 {
			t.Fatalf("link escape %s: %d", mode, got.Code)
		}
	}
}

func TestRoutedNormalizesHubAndLocalMachine(t *testing.T) {
	home := t.TempDir()
	sample := filepath.Join(home, "note.txt")
	if err := os.WriteFile(sample, []byte("hello-hub"), 0600); err != nil {
		t.Fatal(err)
	}
	hub := &Server{home: home, token: "test-only", web: fstest.MapFS{}}
	hub.fleet = newFleet("hub", hub.home)
	hs := httptest.NewServer(hub.Routes())
	defer hs.Close()

	for _, raw := range []string{"", "hub", "HUB", " hub ", "local", "Local", "  LOCAL  "} {
		u := hs.URL + "/api/file?meta=1&path=" + url.QueryEscape(sample) + "&machine=" + url.QueryEscape(raw)
		req, err := http.NewRequest("GET", u, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: cookieName, Value: hub.token})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("machine=%q expected 200 from local Hub, got %d: %s", raw, resp.StatusCode, string(body))
		}
		if !strings.Contains(string(body), `"size":9`) {
			t.Fatalf("machine=%q unexpected meta body: %s", raw, string(body))
		}
	}

	// Unknown remote machine must still attempt fleet forwarding and return 503.
	u := hs.URL + "/api/file?meta=1&path=" + url.QueryEscape(sample) + "&machine=offline-node"
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: cookieName, Value: hub.token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("expected 503 for offline remote machine, got %d", resp.StatusCode)
	}
}

func TestFileImageRevalidationAfterAuth(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	h := f.hub.Routes()
	path := filepath.Join(f.hub.home, "缩略图.png")
	if err := os.WriteFile(path, []byte("abcd"), 0600); err != nil {
		t.Fatal(err)
	}
	get := func(method, params, etag, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/file?path="+url.QueryEscape(path)+"&"+params, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	first := get("GET", "as=image", "", "fixture")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || first.Body.String() != "abcd" || !strings.HasPrefix(tag, "\"") || first.Header().Get("Cache-Control") != "private, max-age=300, must-revalidate" {
		t.Fatalf("%d %v %s", first.Code, first.Header(), first.Body.String())
	}
	for _, cond := range []string{tag, "\"old\", W/" + tag, "*"} {
		w := get("GET", "as=image", cond, "fixture")
		if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
			t.Fatalf("%q: %d %v", cond, w.Code, w.Header())
		}
	}
	if w := get("HEAD", "as=image", "", "fixture"); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "4" {
		t.Fatalf("HEAD: %d %v", w.Code, w.Header())
	}
	if w := get("GET", "as=image", tag, ""); w.Code != 401 || w.Header().Get("X-Collie-Auth") != "required" {
		t.Fatalf("auth: %d %v", w.Code, w.Header())
	}
	if w := get("GET", "as=image&version=old", tag, "fixture"); w.Code != 409 {
		t.Fatalf("version: %d", w.Code)
	}
	for _, q := range []string{"as=image&meta=1", "as=pdf", "download=1", ""} {
		if w := get("GET", q, tag, "fixture"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") != "" {
			t.Fatalf("%q: %d %v", q, w.Code, w.Header())
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("efgh"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if w := get("GET", "as=image", tag, "fixture"); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatal("same size/mtime must still validate content")
	}
}

func TestReadFilePreviewModeAndSingleRTTTunnel(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{home: dir}

	mdContent := strings.Repeat("0123456789abcdef", 6400) // 102400 bytes
	mdPath := filepath.Join(dir, "报告.md")
	if err := os.WriteFile(mdPath, []byte(mdContent), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	smallPath := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(smallPath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(dir, "chart.png")
	if err := os.WriteFile(pngPath, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mp4Path := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(mp4Path, []byte("ftypmp42"), 0o600); err != nil {
		t.Fatal(err)
	}
	nulPath := filepath.Join(dir, "disguised.txt")
	if err := os.WriteFile(nulPath, []byte("abc\x00def"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := func(method, p, extra string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.readFile(rec, httptest.NewRequest(method, "/api/file?path="+url.QueryEscape(p)+extra, nil))
		return rec
	}

	// 1. Default 64 KiB preview for >64 KiB markdown file + follow-up pagination.
	rec := req(http.MethodGet, mdPath, "&preview=1")
	if rec.Code != 200 || rec.Body.Len() != filePreviewDefault || rec.Body.String() != mdContent[:filePreviewDefault] {
		t.Fatalf("preview md: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	h := rec.Header()
	ver := h.Get("X-File-Version")
	if h.Get("X-File-Kind") != "markdown" || h.Get("X-File-Size") != "102400" || h.Get("X-File-Length") != "65536" ||
		h.Get("X-File-Truncated") != "1" || h.Get("X-File-Binary") != "0" || h.Get("X-File-Offset") != "0" ||
		h.Get("X-File-Slices") != "1" || ver == "" || !strings.Contains(h.Get("X-File-Mime"), "text/markdown") ||
		h.Get("X-File-Name") != url.PathEscape("报告.md") || h.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("unexpected preview headers: %+v", h)
	}
	if _, err := time.Parse(time.RFC3339Nano, h.Get("X-File-ModTime")); err != nil {
		t.Fatalf("invalid X-File-ModTime %q: %v", h.Get("X-File-ModTime"), err)
	}
	rest := req(http.MethodGet, mdPath, "&offset=65536&limit=65536&version="+url.QueryEscape(ver))
	if rest.Code != 200 || rest.Body.String() != mdContent[filePreviewDefault:] {
		t.Fatalf("follow-up slice: code=%d len=%d", rest.Code, rest.Body.Len())
	}

	// 2. Custom slice via limit and max_bytes.
	if r := req(http.MethodGet, mdPath, "&preview=1&limit=1024"); r.Code != 200 || r.Body.Len() != 1024 || r.Header().Get("X-File-Length") != "1024" {
		t.Fatalf("custom limit: code=%d len=%d hdr=%s", r.Code, r.Body.Len(), r.Header().Get("X-File-Length"))
	}
	if r := req(http.MethodGet, mdPath, "&preview=1&max_bytes=512"); r.Code != 200 || r.Body.Len() != 512 || r.Header().Get("X-File-Length") != "512" {
		t.Fatalf("custom max_bytes: code=%d len=%d hdr=%s", r.Code, r.Body.Len(), r.Header().Get("X-File-Length"))
	}

	// 3. Small and empty text files.
	if r := req(http.MethodGet, smallPath, "&preview=1"); r.Code != 200 || r.Body.String() != "hello" || r.Header().Get("X-File-Truncated") != "0" || r.Header().Get("X-File-Binary") != "0" {
		t.Fatalf("small preview: code=%d hdr=%+v", r.Code, r.Header())
	}
	if r := req(http.MethodGet, emptyPath, "&preview=1"); r.Code != 200 || r.Body.Len() != 0 || r.Header().Get("X-File-Size") != "0" || r.Header().Get("X-File-Length") != "0" || r.Header().Get("X-File-Truncated") != "0" || r.Header().Get("X-File-Binary") != "0" {
		t.Fatalf("empty preview: code=%d hdr=%+v", r.Code, r.Header())
	}

	// 4. Binary/media files return metadata headers and empty body without forcing 2 RTTs.
	for _, tc := range []struct {
		p, wantKind string
	}{
		{pngPath, "image"},
		{pdfPath, "pdf"},
		{mp4Path, "video"},
		{nulPath, "binary"},
	} {
		r := req(http.MethodGet, tc.p, "&preview=1")
		if r.Code != 200 || r.Body.Len() != 0 || r.Header().Get("X-File-Kind") != tc.wantKind || r.Header().Get("X-File-Binary") != "1" || r.Header().Get("X-File-Truncated") != "1" {
			t.Fatalf("binary preview %s: code=%d len=%d hdr=%+v", tc.wantKind, r.Code, r.Body.Len(), r.Header())
		}
	}

	// 5. Boundary/error cases + HEAD.
	for _, q := range []string{"&preview=1&limit=0", "&preview=1&limit=9999999", "&preview=1&offset=-1"} {
		if r := req(http.MethodGet, mdPath, q); r.Code != 400 {
			t.Fatalf("%s: code=%d, want 400", q, r.Code)
		}
	}
	if r := req(http.MethodGet, mdPath, "&preview=1&version=old"); r.Code != 409 {
		t.Fatalf("stale version: code=%d, want 409", r.Code)
	}
	if r := req(http.MethodHead, mdPath, "&preview=1"); r.Code != 200 || r.Body.Len() != 0 || r.Header().Get("Content-Length") != "65536" {
		t.Fatalf("HEAD preview: code=%d len=%d cl=%s", r.Code, r.Body.Len(), r.Header().Get("Content-Length"))
	}
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "secret.txt")
		_ = os.WriteFile(outside, []byte("no"), 0o600)
		link := filepath.Join(dir, "esc.txt")
		if os.Symlink(outside, link) == nil {
			if r := req(http.MethodGet, link, "&preview=1"); r.Code != 403 {
				t.Fatalf("symlink escape: code=%d, want 403", r.Code)
			}
		}
	}

	// 6. Backward compatibility of ?meta=1 and ?download=1.
	if r := req(http.MethodGet, smallPath, "&meta=1"); r.Code != 200 || !strings.Contains(r.Body.String(), `"size":5`) {
		t.Fatalf("meta compat: code=%d body=%s", r.Code, r.Body.String())
	}
	if r := req(http.MethodGet, smallPath, "&download=1"); r.Code != 200 || r.Body.String() != "hello" || r.Header().Get("X-File-Kind") != "download" {
		t.Fatalf("download compat: code=%d body=%s", r.Code, r.Body.String())
	}

	// 7. Single-RTT Hub -> yamux tunnel -> Node preview + cross-site Expose-Headers.
	node := &Server{home: t.TempDir(), node: true}
	nodeFile := filepath.Join(node.home, "stream.md")
	if err := os.WriteFile(nodeFile, []byte(mdContent), 0o600); err != nil {
		t.Fatal(err)
	}
	var nodeCalls atomic.Int32
	left, right := net.Pipe()
	nodeTunnel, err := yamux.Server(left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nodeTunnel.Close()
	hubTunnel, err := yamux.Client(right, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hubTunnel.Close()
	ns := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nodeCalls.Add(1)
		node.readFile(w, r)
	})}
	go ns.Serve(nodeTunnel)
	defer ns.Close()
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return hubTunnel.Open()
	}}
	defer tr.CloseIdleConnections()
	hub := &Server{home: t.TempDir(), token: "test-only", web: fstest.MapFS{}}
	hub.fleet = newFleet("hub", hub.home)
	hub.fleet.attach(&Machine{ID: "win", Online: true, client: &http.Client{Transport: tr}})
	hs := httptest.NewServer(hub.Routes())
	defer hs.Close()

	httpReq, err := http.NewRequest(http.MethodGet, hs.URL+"/api/file?preview=1&machine=win&path="+url.QueryEscape("~/stream.md"), nil)
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+hub.token)
	httpReq.Header.Set("Origin", "https://other.example")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || nodeCalls.Load() != 1 || string(body) != mdContent[:filePreviewDefault] {
		t.Fatalf("tunnel preview: status=%d calls=%d len=%d", resp.StatusCode, nodeCalls.Load(), len(body))
	}
	expose := resp.Header.Get("Access-Control-Expose-Headers")
	for _, wantHdr := range []string{"X-File-Version", "X-File-ModTime", "X-File-Mime", "X-File-Binary", "X-File-Truncated", "X-File-Slices"} {
		if !strings.Contains(expose, wantHdr) {
			t.Fatalf("missing %s in Access-Control-Expose-Headers: %q", wantHdr, expose)
		}
	}
	if resp.Header.Get("X-File-Kind") != "markdown" || resp.Header.Get("X-File-Size") != "102400" || resp.Header.Get("X-File-Truncated") != "1" {
		t.Fatalf("tunnel headers lost: %+v", resp.Header)
	}
}
