package collie

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const inboxID = "1234567890abcdef1234567890abcdef"

func TestChatInboxRollbackDecisionAndRetry(t *testing.T) {
	f := newRuntimeFixture(t)
	sp := f.sp
	card, _ := sp.Reply(mainThread, "choose", "", []string{"yes", "no"}, false)
	seq := sp.st.Seq
	sub, unsub := sp.subscribe()
	defer unsub()
	if _, err := sp.db.Exec(`CREATE TRIGGER fail_chat BEFORE INSERT ON chat_receipts BEGIN SELECT RAISE(ABORT,'full'); END`); err != nil {
		t.Fatal(err)
	}
	body := chatRequest{Text: "yes", ClientID: inboxID, Re: card.ID}
	f.post(t, "say", body, 503)
	if sp.st.Seq != seq || card.Pick != nil || sp.st.Dismissed[card.ID] || len(sp.st.Triggers) != 0 || len(sp.st.Entries) != 1 || len(sub) != 0 {
		t.Fatal("uncommitted projection")
	}
	disk, err := loadState(sp.db, f.hub.home)
	if err != nil || len(disk.Triggers) != 0 || len(disk.Entries) != 0 || disk.Seq != 0 || len(disk.Threads) != 0 {
		t.Fatal("partial transaction", err)
	}
	if _, err = sp.db.Exec("DROP TRIGGER fail_chat"); err != nil {
		t.Fatal(err)
	}
	got := f.post(t, "say", body, 200)
	disk, err = loadState(sp.db, f.hub.home)
	if err != nil || len(disk.Triggers) != 1 || len(disk.Entries) != 2 || disk.Seq != seq+2 || disk.Threads[mainThread].Triggers[0] != got["trigger"] || disk.Entries[0].Pick.By != got["entry"] || !disk.Dismissed[card.ID] || len(sub) != 1 {
		t.Fatal("incomplete receipt", err)
	}
}

type lostChatResponse struct{ *httptest.ResponseRecorder }

func (lostChatResponse) Write([]byte) (int, error) { return 0, errors.New("lost connection") }
func TestChatInboxLostResponseAndRestart(t *testing.T) {
	f := newRuntimeFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"client_id":"`+inboxID+`","text":"hello"}`))
	f.hub.superSay(lostChatResponse{httptest.NewRecorder()}, req)
	st, err := loadState(f.sp.db, f.hub.home)
	if err != nil || len(st.Entries) != 1 || len(st.Triggers) != 1 {
		t.Fatal("not durable", err)
	}
	f.sp.st = st
	body := chatRequest{Text: "hello", ClientID: inboxID}
	want := map[string]any{"entry": st.Entries[0].ID, "trigger": st.Triggers[0].ID}
	for range 2 {
		if got := f.post(t, "say", body, 200); !reflect.DeepEqual(got, want) {
			t.Fatal(got)
		}
	}
	body.Text = "different"
	f.post(t, "say", body, 409)
	body.Text = "hello"
	body.Model = "other"
	f.post(t, "say", body, 409)
	if len(st.Entries) != 1 || len(st.Triggers) != 1 {
		t.Fatal("duplicate dispatch")
	}
}
func TestChatInboxLegacyReceipt(t *testing.T) {
	f := newRuntimeFixture(t)
	body := chatRequest{Text: "hello", ClientID: inboxID}
	want := f.post(t, "say", body, 200)
	if _, err := f.sp.db.Exec("DELETE FROM chat_receipts"); err != nil {
		t.Fatal(err)
	}
	if got := f.post(t, "say", body, 200); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	body.Text = "other"
	f.post(t, "say", body, 409)
	f.post(t, "say", map[string]string{"text": "old client"}, 200)
	st, err := loadState(f.sp.db, f.hub.home)
	if err != nil || len(st.Entries) != 2 || len(st.Triggers) != 2 {
		t.Fatal("legacy persistence", err)
	}
}
