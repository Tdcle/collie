package collie

import (
	"context"
	"testing"
	"time"
)

func TestMainTurnOnlyOwnsDeliveredHumanEntries(t *testing.T) {
	s, sp, _ := newMockHerdrEnv(t, nil)
	sp.routerAskedAt = time.Now()
	sp.routerAskedChat = true
	sp.lastRouter = []*Trigger{{Source: "worker", Ref: "bg"}, {Source: "chat", Thread: "other", Ref: "foreign"}, {Source: "chat", Thread: mainThread, Ref: "e6"}}
	if got := s.superState(context.Background()).Router.ChatEntries; len(got) != 1 || got[0] != "e6" {
		t.Fatal(got)
	}
	sp.routerAskedChat = false
	if got := s.superState(context.Background()).Router.ChatEntries; got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}
func TestHumanAttachmentSummary(t *testing.T) {
	for _, txt := range []string{"看看\n\n附件：\n/tmp/upload/a.pdf", "看看\r\n\r\n附件：\r\nC:\\upload\\a.pdf"} {
		if got := humanText(txt); got != "看看 📎" {
			t.Fatal(got)
		}
	}
}
