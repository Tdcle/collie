package collie

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalNotifyRoute(t *testing.T) {
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{})
	const valid = `{"title":"Collie","body":"完成","hash":"#/p/%251","tag":"a"}`
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		status int
	}{
		{"method", func(r *http.Request) { r.Method = "GET" }, 405},
		{"remote", func(r *http.Request) { r.RemoteAddr = "10.1.2.3:42" }, 403},
		{"local header", func(r *http.Request) { r.Header.Del("X-Collie-Local") }, 403},
		{"origin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:1234") }, 403},
		{"fetch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"auth", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"browser", func(r *http.Request) {}, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := localPickRequest(valid)
			r.URL.Path = "/_local/notify"
			tc.change(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d %s", w.Code, w.Body)
			}
		})
	}
	lo := newLocalOpenHandler(hub.URL, 17788, localUIConfig{})
	var got *localNotification
	lo.notify = func(token string, n *localNotification) bool {
		got = n
		return token == "desk"
	}
	r := localPickRequest("")
	r.Method, r.URL.Path = "GET", "/_local/info"
	r.Header.Set("X-Collie-Desktop", "desk")
	w := httptest.NewRecorder()
	lo.handleInfo(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"notify":true`) || got != nil {
		t.Fatalf("info: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{"{", 400}, {"{}", 400}, {strings.Repeat("x", maxLocalOpenBody+1), 413},
		{strings.Replace(valid, "#/p/%251", "https://example.org", 1), 400},
		{strings.Replace(valid, "完成", `\u0000`, 1), 400}, {valid, 200},
	} {
		r := localPickRequest(tc.body)
		r.URL.Path = "/_local/notify"
		r.Header.Set("X-Collie-Desktop", "desk")
		w := httptest.NewRecorder()
		lo.handleNotify(w, r)
		if w.Code != tc.status || (got != nil) != (tc.status == 200) {
			t.Fatalf("got %d %s delivered=%+v", w.Code, w.Body, got)
		}
	}
	if *got != (localNotification{"Collie", "完成", "#/p/%251", "a"}) {
		t.Fatal(got)
	}
}
