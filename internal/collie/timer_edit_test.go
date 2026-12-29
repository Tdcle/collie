package collie

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTimerEditAPI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sp := &Super{st: defaultState(dir), db: db}
	srv := &Server{sup: sp, token: "test-token", node: true}
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	request := func(method, path, body string, status int, result any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body.String(), status)
		}
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}

	const path = "/api/super/timers"
	var original Timer
	request("POST", path, `{"text":"old","spec":"every 1h","thread":"chat:work","target":"worker","owner":"you"}`, 200, &original)
	item := path + "/" + original.ID
	last := time.Now().Add(-time.Hour)
	sp.st.Timers[0].LastRun = &last
	edit := func(body string) Timer {
		t.Helper()
		var got Timer
		request("PATCH", item, body, 200, &got)
		st, err := loadState(db, dir)
		if err != nil || len(st.Timers) != 1 {
			t.Fatalf("reload edited timer: %v", err)
		}
		for _, timer := range []*Timer{&got, sp.st.Timers[0], st.Timers[0]} {
			if timer.ID != original.ID || timer.Thread != "chat:work" || timer.Target != "worker" ||
				timer.Owner != "you" || timer.LastRun == nil || !timer.LastRun.Equal(last) ||
				timer.Text != got.Text || timer.Spec != got.Spec || timer.Enabled != got.Enabled || !timer.NextRun.Equal(got.NextRun) {
				t.Fatalf("response, scheduler and storage must agree: response=%+v timer=%+v", got, timer)
			}
		}
		return got
	}
	got := edit(`{"text":"  revised  "}`)
	if got.Text != "revised" || got.Spec != original.Spec || !got.Enabled || !got.NextRun.Equal(original.NextRun) {
		t.Fatalf("text edit moved the schedule or lost content: %+v", got)
	}

	before := time.Now()
	got = edit(`{"spec":" every 2h "}`)
	if got.Spec != "every 2h" || got.NextRun.Before(before.Add(2*time.Hour)) || got.NextRun.After(time.Now().Add(2*time.Hour)) {
		t.Fatalf("expected new two-hour schedule: %+v", got)
	}
	if replay := edit(`{"spec":"every 2h","enabled":true}`); !replay.NextRun.Equal(got.NextRun) {
		t.Fatalf("replaying the edit postponed the timer: %+v", replay)
	}
	if got = edit(`{"enabled":false}`); got.Enabled || !got.NextRun.IsZero() {
		t.Fatalf("disabled timer still scheduled: %+v", got)
	}
	if got = edit(`{"spec":"in 3h"}`); got.Enabled || !got.NextRun.IsZero() || got.Spec != "in 3h" {
		t.Fatalf("editing a disabled timer reactivated it: %+v", got)
	}
	before = time.Now()
	got = edit(`{"enabled":true}`)
	if !got.Enabled || got.NextRun.Before(before.Add(3*time.Hour)) || got.NextRun.After(time.Now().Add(3*time.Hour)) {
		t.Fatalf("reactivation failed to schedule the edited spec: %+v", got)
	}

	for _, tc := range []struct {
		body, message string
	}{
		{`{"text":"partial","spec":"weekly xyz 09:00","enabled":false}`, "unknown day"},
		{`{"text":"  ","spec":"every 8h"}`, "text"},
		{`{"spec":"every 1h trailing"}`, "spec"},
		{`{"spec":"every 5s","enabled":false}`, "duration"},
		{`{"enabled":"true"}`, "enabled"},
		{`{"text":null}`, "text"},
		{`{}`, "provide"},
	} {
		var failure struct{ Error string }
		request("PATCH", item, tc.body, 400, &failure)
		if !strings.Contains(failure.Error, tc.message) {
			t.Fatalf("body=%s: unexpected error %q", tc.body, failure.Error)
		}
	}
	var failure struct{ Error string }
	request("PATCH", path+"/missing", `{"text":"new"}`, 404, &failure)
	if !strings.Contains(failure.Error, "missing") {
		t.Fatalf("missing timer: %q", failure.Error)
	}
	var list struct{ Timers []Timer }
	request("GET", path, "", 200, &list)
	if len(list.Timers) != 1 {
		t.Fatalf("unexpected timer list: %+v", list.Timers)
	}
	unchanged := list.Timers[0]
	if unchanged.Text != "revised" || unchanged.Spec != got.Spec || !unchanged.Enabled || !unchanged.NextRun.Equal(got.NextRun) {
		t.Fatalf("rejected edit changed the timer: %+v", unchanged)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	request("PATCH", item, `{"text":"unsaved"}`, 500, &failure)
	if sp.st.Timers[0].Text != "revised" {
		t.Fatal("scheduler picked up an edit after persistence failed")
	}
}

func TestOnRestartTimerIsConsumedOnceAfterStartup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sp := &Super{st: defaultState(dir), db: db}
	srv := &Server{sup: sp, token: "test-token", node: true}
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	r := httptest.NewRequest("POST", "/api/super/timers", strings.NewReader(`{"spec":"on-restart","text":"resume after deploy","thread":"chat:main","target":""}`))
	r.Header.Set("Authorization", "Bearer test-token")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("register on-restart: %d %s", w.Code, w.Body.String())
	}
	if len(sp.st.Triggers) != 0 {
		t.Fatal("registration triggered immediately")
	}
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	ids := sp.pendingRestartTimerIDs()
	if len(ids) != 1 {
		t.Fatalf("startup did not find persisted task: %v", ids)
	}
	sp.fireRestartTimers(ids)
	if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Text != "resume after deploy" || len(sp.st.Timers) != 0 {
		t.Fatalf("startup did not enqueue and consume task: triggers=%+v timers=%+v", sp.st.Triggers, sp.st.Timers)
	}
	sp.fireRestartTimers(ids) // duplicate callback / later startup pass
	if len(sp.st.Triggers) != 1 {
		t.Fatalf("restart task fired more than once: %+v", sp.st.Triggers)
	}
	loaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Triggers) != 1 || len(loaded.Timers) != 0 {
		t.Fatalf("trigger and consumption were not persisted together: triggers=%d timers=%d", len(loaded.Triggers), len(loaded.Timers))
	}
}
