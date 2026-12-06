package collie

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestTurnTailRetainsStartWithinBudget(t *testing.T) {
	tr := &transcript{}
	for i := 0; i < 100; i++ {
		tr.add(&Message{Kind: "tool"})
	}
	tr.msgs[8].Kind = "user"
	if got := tr.view()[0]; got != tr.msgs[8] {
		t.Fatalf("lost long turn start")
	}
	tr.msgs[89].Kind = "user"
	if n := len(tr.view()); n != maxMessages {
		t.Fatalf("normal window %d", n)
	}
	for i := 0; i < maxTurnTail; i++ {
		tr.add(&Message{Kind: "tool"})
	}
	if n := len(tr.view()); n != maxMessages {
		t.Fatalf("unbounded tail %d", n)
	}
}

func TestEarlierGoneResponse(t *testing.T) {
	s, _, _ := newMockHerdrEnv(t, nil)
	req := httptest.NewRequest("GET", "/api/panes/gone/earlier?before=100", nil)
	req.SetPathValue("id", "gone")
	w := httptest.NewRecorder()
	s.paneEarlier(w, req)
	var out struct{ Code string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 404 || out.Code != "pane_agent_gone" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
