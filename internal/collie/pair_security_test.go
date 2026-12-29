package collie

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPairInvalidInputNeverIssuesCode(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	for _, body := range []string{"", "{", "null", "{}{}", `{"kind":1}`, `{"kind":null}`, `{"kind":"other"}`, `{"kind":"machine"} xxx`} {
		w := httptest.NewRecorder()
		f.hub.pairNew(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 400 || len(f.hub.auths.codes) != 0 {
			t.Fatalf("%q issued code or status %d", body, w.Code)
		}
	}
}

func TestPairLegacyRefreshRemoteAndRevoke(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.hub.hubRoutes(f.api)
	for _, body := range []string{"{}", `{"kind":""}`, `{"kind":"browser"}`, `{"kind":"machine"}`} {
		post := func(path, body string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("POST", path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer fixture")
			w := httptest.NewRecorder()
			f.api.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
			}
			return w
		}
		var c struct{ Code, Kind string }
		json.Unmarshal(post("/api/pair/new", body).Body.Bytes(), &c)
		remote := strings.Contains(body, "browser") || c.Kind == "machine"
		req := fmt.Sprintf(`{"code":%q}`, c.Code)
		if remote {
			req = fmt.Sprintf(`{"code":%q,"kind":%q,"want_token":true}`, c.Code, c.Kind)
		}
		w := post("/api/pair", req)
		var d struct{ ID, Token string }
		json.Unmarshal(w.Body.Bytes(), &d)
		r := httptest.NewRequest("GET", "/api/events", nil)
		if remote {
			r.Header.Set("Authorization", "Bearer "+d.Token)
		} else {
			r.AddCookie(w.Result().Cookies()[0])
		}
		for range 2 {
			if _, dev := f.hub.identity(r); dev == nil || dev.ID != d.ID {
				t.Fatal("refresh failed")
			}
		}
		post("/api/devices/"+d.ID+"/delete", "{}")
		if _, dev := f.hub.identity(r); dev != nil {
			t.Fatal("revoked device")
		}
	}
}

func TestNoQueryCredentialsOrBannerSecrets(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	r := httptest.NewRequest("GET", "/api/events?access_token=fixture", nil)
	r.Header.Set("Accept", "text/event-stream")
	if master, d := f.hub.identity(r); master || d != nil {
		t.Fatal("query authorized")
	}
	var b bytes.Buffer
	f.hub.publicURLs = []string{"https://private@hub.example/?t=fixture#private"}
	printBanner(&b, f.hub, &net.TCPAddr{Port: 7788})
	fmt.Fprintln(safeLog{&b}, "GET /?pair=private https://hub/?a=1&access_token=fixture")
	if strings.Contains(b.String(), "fixture") || strings.Contains(b.String(), "private") || len(f.hub.auths.codes) > 0 || !strings.Contains(b.String(), "collie pair") {
		t.Fatal("unsafe banner or log")
	}
}
