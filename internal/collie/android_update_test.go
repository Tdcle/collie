package collie

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const androidAPI = "/api/client/android/"

func androidFixture(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s, sp := newTestServerEnv(t)
	s.auths = newAuth(sp.db, "owner")
	s.auths.devices[hashToken("phone")] = &Device{Kind: "browser"}
	s.auths.devices[hashToken("node")] = &Device{Kind: "machine"}
	return s, s.Routes()
}

func androidRequest(h http.Handler, req *http.Request, token string) *httptest.ResponseRecorder {
	if token == "phone" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func androidForm(t *testing.T, code, name, apk string, extra io.Reader) *http.Request {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	for k, v := range map[string]string{"version_code": code, "version_name": name, "notes": "修复与改进"} {
		if v != "" {
			if err := m.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	if apk != "" {
		p, err := m.CreateFormFile("apk", "../../escape.apk")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(p, apk); err != nil {
			t.Fatal(err)
		}
	}
	n := b.Len()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	var body io.Reader = &b
	if extra != nil {
		body = io.MultiReader(bytes.NewReader(b.Bytes()[:n]), extra, bytes.NewReader(b.Bytes()[n:]))
	}
	r := httptest.NewRequest("POST", androidAPI+"publish", body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	return r
}

func TestAndroidUpdateAuth(t *testing.T) {
	_, h := androidFixture(t)
	for path, method := range map[string]string{"latest": "GET", "apk": "GET", "publish": "POST"} {
		for token, want := range map[string]int{"": 401, "invalid": 401, "node": 403} {
			w := androidRequest(h, httptest.NewRequest(method, androidAPI+path, nil), token)
			if w.Code != want {
				t.Errorf("%s %q: %d", path, token, w.Code)
			}
		}
	}
	r := androidForm(t, "2", "0.2.0", "PK\x03\x04test", nil)
	r.Header.Set("Origin", "https://other.example")
	if w := androidRequest(h, r, "phone"); w.Code != 403 {
		t.Fatalf("cross-origin cookie: %d", w.Code)
	}
	w := androidRequest(h, httptest.NewRequest("GET", androidAPI+"latest", nil), "phone")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"available":false}` {
		t.Fatal(w)
	}
	if w := androidRequest(h, httptest.NewRequest("GET", androidURL, nil), "owner"); w.Code != 404 {
		t.Fatal(w)
	}
}

type androidFiller struct{}

func (androidFiller) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestAndroidUpdateValidation(t *testing.T) {
	s, h := androidFixture(t)
	const apk = "PK\x03\x04test"
	for _, tc := range []struct{ code, name, data string }{
		{"", "v", apk}, {"2", "", apk}, {"2", "v", ""}, {"2", "v", "PK"}, {"2", "v", "bad magic"},
		{"0", "v", apk}, {"-1", "v", apk}, {"2147483648", "v", apk}, {"1.5", "v", apk},
	} {
		w := androidRequest(h, androidForm(t, tc.code, tc.name, tc.data, nil), "owner")
		if w.Code != 400 {
			t.Errorf("%v: %d", tc, w.Code)
		}
	}
	r := androidForm(t, "2", "v", apk, io.LimitReader(androidFiller{}, androidMaxSize-int64(len(apk))+1))
	if w := androidRequest(h, r, "owner"); w.Code != 413 {
		t.Fatalf("oversize: %d", w.Code)
	}
	files, err := os.ReadDir(filepath.Join(s.sup.dir, androidDir))
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestAndroidUpdatePublish(t *testing.T) {
	s, h := androidFixture(t)
	dir := filepath.Join(s.sup.dir, androidDir)
	for i, apk := range []string{"PK\x03\x04one", "PK\x03\x04two"} {
		code := i + 2
		name := fmt.Sprintf("0.%d.0", code)
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(apk)))
		w := androidRequest(h, androidForm(t, strconv.Itoa(code), name, apk, nil), []string{"owner", "phone"}[i])
		var meta androidRelease
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &meta) != nil || !meta.Available || meta.VersionCode != code ||
			meta.VersionName != name || meta.Notes != "修复与改进" || meta.SHA256 != sum || meta.Size != int64(len(apk)) ||
			meta.UpdatedAt.IsZero() || meta.DownloadURL != androidURL {
			t.Fatalf("publish: %d %s", w.Code, w.Body)
		}
		bad := androidRequest(h, androidForm(t, "4", "v", "broken", nil), "owner")
		if bad.Code != 400 {
			t.Fatal(bad)
		}
		latest := androidRequest(h, httptest.NewRequest("GET", androidAPI+"latest", nil), "phone")
		if latest.Code != 200 || latest.Body.String() != w.Body.String() {
			t.Fatal(latest)
		}
		data := androidRequest(h, httptest.NewRequest("GET", androidURL, nil), "phone")
		if data.Code != 200 || data.Body.String() != apk {
			t.Fatal(data)
		}
		for k, v := range map[string]string{
			"Content-Type":        "application/vnd.android.package-archive",
			"Content-Disposition": `attachment; filename="collie-android.apk"`,
			"Content-Length":      strconv.Itoa(len(apk)),
			"ETag":                strconv.Quote(sum),
			"X-Content-SHA256":    sum,
		} {
			if data.Header().Get(k) != v {
				t.Errorf("%s: %s", k, data.Header().Get(k))
			}
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 2 {
			t.Fatal(files, err)
		}
		if _, err := os.Stat(filepath.Join(s.sup.dir, "escape.apk")); !os.IsNotExist(err) {
			t.Fatal("filename escaped")
		}
	}
	// Simulate a crash between replacing the APK and committing latest.json.
	path := filepath.Join(dir, androidAPK)
	if err := os.Rename(path, filepath.Join(dir, androidPrevious)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("PK\x03\x04new"), 0600); err != nil {
		t.Fatal(err)
	}
	w := androidRequest(h, httptest.NewRequest("GET", androidURL, nil), "owner")
	if w.Code != 200 || w.Body.String() != "PK\x03\x04two" {
		t.Fatal(w)
	}
}

func TestAndroidUpdateAtomic(t *testing.T) {
	_, h := androidFixture(t)
	publish := func(i int) {
		r := androidForm(t, strconv.Itoa(i), "v", fmt.Sprintf("PK\x03\x04%03d", i), nil)
		if w := androidRequest(h, r, "owner"); w.Code != 200 {
			t.Errorf("publish: %d %s", w.Code, w.Body)
		}
	}
	publish(1)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for range 16 {
				w := androidRequest(h, httptest.NewRequest("GET", androidURL, nil), "owner")
				if w.Code != 200 || w.Header().Get("X-Content-SHA256") != fmt.Sprintf("%x", sha256.Sum256(w.Body.Bytes())) {
					t.Errorf("inconsistent snapshot: %d %s", w.Code, w.Body)
				}
			}
		})
	}
	for i := 2; i <= 10; i++ {
		publish(i)
	}
	wg.Wait()
}
