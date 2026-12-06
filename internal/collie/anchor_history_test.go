package collie

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestAnchorHistoryWindow(t *testing.T) {
	s, sp, _ := newMockHerdrEnv(t, nil)
	var ids []string
	for i := 0; i < 131; i++ {
		e := sp.addEntryLocked("collie", mainThread, "main", "", "")
		ids = append(ids, e.ID)
	}
	other := sp.addEntryLocked("user", "other", "elsewhere", "", "")
	for _, tc := range []struct {
		query       string
		code, count int
		first, last string
		more, newer bool
	}{
		{"around=" + ids[66], 200, 120, ids[6], ids[125], true, true},
		{"around=" + ids[0], 200, 60, ids[0], ids[59], false, true},
		{"after=" + ids[125], 200, 5, ids[126], ids[130], false, false},
		{"before=" + ids[6], 200, 6, ids[0], ids[5], false, false},
		{"around=" + other.ID, 404, 0, "", "", false, false},
		{"around=t7", 400, 0, "", "", false, false},
	} {
		w := httptest.NewRecorder()
		s.superEarlier(w, httptest.NewRequest("GET", "/api/super/earlier?"+tc.query, nil))
		if w.Code != tc.code {
			t.Fatalf("%s status %d: %s", tc.query, w.Code, w.Body.String())
		}
		if w.Code != 200 {
			continue
		}
		var out struct {
			Entries []*Entry
			More    bool
			Newer   bool `json:"more_newer"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Entries) != tc.count || out.Entries[0].ID != tc.first || out.Entries[tc.count-1].ID != tc.last || out.More != tc.more || out.Newer != tc.newer {
			t.Fatalf("bad window %s (%d entries)", tc.query, len(out.Entries))
		}
	}
}
