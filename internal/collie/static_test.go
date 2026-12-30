package collie

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lihuanyu0w0/collie/web"
)

func TestStaticRepresentations(t *testing.T) {
	t.Parallel()
	h := (&Server{web: web.FS}).static()
	get := func(path, accept, validator string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Accept-Encoding", accept)
		if validator != "" {
			req.Header.Set("If-None-Match", validator)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatal(rec.Header())
		}
		return rec
	}
	total := 0
	for _, path := range []string{"/", "/app.js", "/app.css", "/highlight.js", "/math.js", "/quota.js", "/artifacts.js", "/icon.svg"} {
		raw := get(path, "", "")
		etag := raw.Header().Get("ETag")
		encoded := get(path, "br, GZip; q=1", etag)
		gzTag := encoded.Header().Get("ETag")
		if raw.Code != 200 || encoded.Code != 200 || etag == "" || gzTag == "" || etag == gzTag || raw.Header().Get("Content-Encoding") != "" || encoded.Header().Get("Content-Encoding") != "gzip" || raw.Header().Get("Content-Type") != encoded.Header().Get("Content-Type") {
			t.Fatalf("%s: %v %v", path, raw.Header(), encoded.Header())
		}
		total += encoded.Body.Len()
		reader, err := gzip.NewReader(encoded.Body)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.Equal(decoded, raw.Body.Bytes()) {
			t.Fatalf("%s: invalid gzip: %v", path, err)
		}
		for accept, tag := range map[string]string{"gzip": gzTag, "identity": etag} {
			cached := get(path, accept, `"other", W/`+tag)
			if cached.Code != 304 || cached.Body.Len() != 0 || cached.Header().Get("ETag") != tag {
				t.Fatalf("%s: %v", path, cached)
			}
		}
	}
	t.Logf("cold static gzip: %d bytes", total)
	for header, want := range map[string]string{"br": "", "gzip;q=0, *;q=1": "", "gzip;q=0.4,identity;q=0.8": "", "*": "gzip", "*;q=0, gzip": "gzip", "gzip;q=bogus": ""} {
		if got := get("/app.css", header, "").Header().Get("Content-Encoding"); got != want {
			t.Errorf("%q: got %q want %q", header, got, want)
		}
	}
	if got := get("/", "identity;q=0, gzip;q=0", "").Code; got != 406 {
		t.Fatal(got)
	}
}

func TestStaticGzipDoesNotWrapEvents(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.hub.web = web.FS
	ts := httptest.NewServer(f.hub.Routes())
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 10 * time.Second

	// With Accept-Encoding: gzip, SSE uses streaming gzip (never buffered by apiGzip).
	req, _ := http.NewRequest("GET", ts.URL+"/api/events?workers=index", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") ||
		res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatal(res.Status, res.Header)
	}
	gr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatalf("streaming SSE gzip header failed: %v", err)
	}
	_ = gr.Close()

	// Without Accept-Encoding: gzip, SSE remains uncompressed.
	reqPlain, _ := http.NewRequest("GET", ts.URL+"/api/events?workers=index", nil)
	reqPlain.Header.Set("Authorization", "Bearer fixture")
	resPlain, err := client.Do(reqPlain)
	if err != nil {
		t.Fatal(err)
	}
	defer resPlain.Body.Close()
	if resPlain.StatusCode != 200 || !strings.HasPrefix(resPlain.Header.Get("Content-Type"), "text/event-stream") || resPlain.Header.Get("Content-Encoding") != "" {
		t.Fatal(resPlain.Status, resPlain.Header)
	}
}
