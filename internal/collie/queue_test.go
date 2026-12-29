package collie

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func getTriggerFeed(t *testing.T, s *Server, query string, status int) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.superTriggers(w, httptest.NewRequest("GET", "/api/super/triggers"+query, nil))
	if w.Code != status {
		t.Fatalf("%s: HTTP %d: %s", query, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestQueuedTriggersPagination(t *testing.T) {
	t.Parallel()
	now := time.Now()
	st := &State{Triggers: []*Trigger{
		{ID: "t2", Status: "queued", Targets: []string{"w"}, At: now},
		{ID: "t10", Status: "queued", Targets: []string{"w", "other"}, At: now.Add(-time.Minute),
			Text: "private body", Key: "private key", MemoryHints: []string{"private hint"}},
		{ID: "t11", Status: "queued", Targets: []string{"other"}, At: now},
		{ID: "t12", Status: "ignored", Targets: []string{"w"}},
		{ID: "t13", Status: "observed", Targets: []string{"w"}},
	}}
	for i := 14; i <= 150; i++ {
		st.Triggers = append(st.Triggers, &Trigger{ID: fmt.Sprintf("t%d", i), Status: "delivered"})
	}
	// A recovered trigger may appear after newer IDs.
	st.Triggers = append(st.Triggers, &Trigger{ID: "t9", Status: "queued", Targets: []string{"w"}, At: now.Add(time.Hour)})
	st.Threads = map[string]*Thread{"main": {ID: "main", Title: "private thread"}}
	s := &Server{sup: &Super{st: st}}
	get := func(query string) queuePage {
		t.Helper()
		body := getTriggerFeed(t, s, "?queued=1"+query, 200)
		var page queuePage
		if err := json.Unmarshal([]byte(body), &page); err != nil || page.Triggers == nil ||
			strings.Contains(body, "private") || strings.Contains(body, `"text"`) || strings.Contains(body, `"threads"`) {
			t.Fatalf("unexpected queue response: %s (%v)", body, err)
		}
		return page
	}
	first := get("&target=w&limit=2")
	if len(first.Triggers) != 2 || first.Triggers[0].ID != "t10" || first.Triggers[1].ID != "t9" || first.NextBefore != "t9" {
		t.Fatalf("first page: %+v", first)
	}
	item := first.Triggers[0]
	if item.Status != "queued" || item.WaitSeconds < 60 || first.Triggers[1].WaitSeconds != 0 ||
		!item.At.Equal(st.Triggers[1].At) || !slices.Equal(item.Targets, []string{"w", "other"}) {
		t.Fatalf("diagnostics: %+v", first)
	}
	// The cursor is a numeric boundary even when its trigger has left the queue.
	st.Triggers[len(st.Triggers)-1].Status = "delivered"
	last := get("&target=w&limit=1&before=" + first.NextBefore)
	if len(last.Triggers) != 1 || last.Triggers[0].ID != "t2" || last.NextBefore != "" {
		t.Fatalf("last page: %+v", last)
	}
	if empty := get("&before=t2"); len(empty.Triggers) != 0 || empty.NextBefore != "" {
		t.Fatalf("empty page: %+v", empty)
	}
}

func TestQueuedTriggersRouterAndLimits(t *testing.T) {
	t.Parallel()
	st := &State{}
	for i := 1; i <= queueMaxLimit+1; i++ {
		st.Triggers = append(st.Triggers, &Trigger{ID: fmt.Sprintf("t%d", i), Status: "queued", At: time.Now()})
	}
	s := &Server{sup: &Super{st: st}}
	for _, limit := range []int{queueDefaultLimit, queueMaxLimit} {
		query := "?queued=true&target=collie"
		if limit != queueDefaultLimit {
			query += fmt.Sprintf("&limit=%d", limit)
		}
		var page queuePage
		body := getTriggerFeed(t, s, query, 200)
		if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Triggers) != limit ||
			page.NextBefore != page.Triggers[limit-1].ID || !slices.Equal(page.Triggers[0].Targets, []string{routerName}) {
			t.Fatalf("limit %d: %+v (%v)", limit, page, err)
		}
	}
	if st.Triggers[0].ID != "t1" || st.Triggers[0].Targets != nil {
		t.Fatal("query changed live triggers")
	}
	for _, bad := range []string{"before=", "before=t0", "before=t01", "before=12", "before=e2", "before=t9223372036854775808",
		"limit=0", "limit=-1", "limit=241", "limit=abc"} {
		getTriggerFeed(t, s, "?queued=1&"+bad, 400)
	}
}

func TestSuperTriggersDefaultFeed(t *testing.T) {
	t.Parallel()
	st := &State{Threads: make(map[string]*Thread)}
	for i := 1; i <= 121; i++ {
		st.Triggers = append(st.Triggers, &Trigger{ID: fmt.Sprintf("t%d", i), Status: "delivered", Text: strings.Repeat("x", 700)})
	}
	st.Triggers[0].Status = "queued"
	for i := 1; i <= 41; i++ {
		id := fmt.Sprintf("thread%d", i)
		st.Threads[id] = &Thread{ID: id, LastAt: time.Unix(int64(i), 0)}
	}
	s := &Server{sup: &Super{st: st}}
	var feed struct {
		Triggers []Trigger
		Threads  []Thread
	}
	body := getTriggerFeed(t, s, "", 200)
	if err := json.Unmarshal([]byte(body), &feed); err != nil || len(feed.Triggers) != 120 ||
		feed.Triggers[0].ID != "t121" || feed.Triggers[119].ID != "t2" || feed.Triggers[0].Text != clip(st.Triggers[120].Text, 600) ||
		len(feed.Threads) != 40 || feed.Threads[0].ID != "thread41" || strings.Contains(body, "next_before") {
		t.Fatalf("default feed changed: %d triggers, %d threads (%v)", len(feed.Triggers), len(feed.Threads), err)
	}
}

func TestCLIQueueList(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/super/triggers" || q.Get("queued") != "1" ||
			r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("unexpected queue request: %s %s", r.Method, r.URL)
		}
		if q.Get("target") == "" {
			fmt.Fprint(w, `{"threads":[],"triggers":[{"id":"t5","text":"private body"}]}`)
			return
		}
		if q.Get("target") != "w+1 & 2" || q.Get("before") != "t9" || q.Get("limit") != "1" {
			t.Errorf("unexpected filters: %s", r.URL)
		}
		fmt.Fprint(w, `{"triggers":[{"id":"t7","wait_seconds":42,"targets":["w+1 & 2"],"status":"queued","text":"private body"}],"next_before":"t7"}`)
	}))
	defer hub.Close()
	t.Setenv("COLLIE_HOME", t.TempDir())
	for name, value := range map[string]string{"addr": hub.URL, "token": "fixture"} {
		if err := os.WriteFile(filepath.Join(collieDir(), name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := os.CreateTemp(t.TempDir(), "queue")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()
	queue := cliCommands["queue"]
	if err := queue([]string{"list", "--target", "w+1 & 2", "--limit", "1", "--before", "t9"}); err != nil {
		t.Fatal(err)
	}
	if err := queue([]string{"list"}); err == nil || !strings.Contains(err.Error(), "Hub version") {
		t.Fatalf("legacy inbox response: %v", err)
	}
	b, err := os.ReadFile(out.Name())
	var page queuePage
	if err != nil || strings.Contains(string(b), "private") || json.Unmarshal(b, &page) != nil ||
		len(page.Triggers) != 1 || page.Triggers[0].ID != "t7" || page.Triggers[0].WaitSeconds != 42 ||
		page.Triggers[0].Status != "queued" || !slices.Equal(page.Triggers[0].Targets, []string{"w+1 & 2"}) || page.NextBefore != "t7" {
		t.Fatalf("queue output: %s (%v)", b, err)
	}
	for _, args := range [][]string{nil, {"cancel", "e7"}, {"list", "extra"}, {"list", "--limit", "0"}} {
		if err := queue(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
