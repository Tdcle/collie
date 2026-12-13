package collie

import (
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
