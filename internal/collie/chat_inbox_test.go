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
	t.Parallel()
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
	t.Parallel()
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

func TestChatInboxFileMachinePersistence(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)

	// 1. Remote file_machine persists on user Entry.Machine without bleeding into dispatch override.
	f.post(t, "say", chatRequest{
		Text:        "看看这张图\n\n附件：\nC:\\Users\\26422\\.collie\\uploads\\shot.png",
		FileMachine: "wlc",
	}, 200)
	// 2. Local Hub file_machine ("local") normalizes to "hub" without bleeding into dispatch override.
	f.post(t, "say", chatRequest{
		Text:        "本地截图\n\n附件：\n/root/.collie/uploads/shot.png",
		FileMachine: "local",
	}, 200)
	// 3. Independent file_machine vs dispatch machine override.
	f.post(t, "say", chatRequest{
		Text:        "在 Hub 处理 Win 的图\n\n附件：\nC:\\Users\\26422\\.collie\\uploads\\shot2.png",
		Machine:     "hub",
		FileMachine: "wlc",
		Override:    true,
	}, 200)
	// 4. Empty file_machine leaves Entry.Machine empty.
	f.post(t, "say", chatRequest{
		Text: "纯文本或混传多机",
	}, 200)

	st, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 4 || len(st.Triggers) != 4 {
		t.Fatalf("expected 4 entries and 4 triggers, got %d/%d", len(st.Entries), len(st.Triggers))
	}
	wantMachines := []string{"wlc", "hub", "wlc", ""}
	for i, want := range wantMachines {
		if got := st.Entries[i].Machine; got != want {
			t.Errorf("entry[%d].Machine = %q, want %q", i, got, want)
		}
	}
	if strings.Contains(st.Triggers[0].Text, "--machine wlc") {
		t.Errorf("file_machine leaked into dispatch override hint: %q", st.Triggers[0].Text)
	}
	if strings.Contains(st.Triggers[1].Text, "--machine hub") {
		t.Errorf("local file_machine leaked into dispatch override hint: %q", st.Triggers[1].Text)
	}
	if !strings.Contains(st.Triggers[2].Text, "--machine hub") {
		t.Errorf("expected explicit dispatch override --machine hub in trigger[2], got %q", st.Triggers[2].Text)
	}
}

func TestChatInboxComposerReceipt(t *testing.T) {
	// Fingerprint of the pre-capsule JSON, including empty legacy fields.
	if (chatRequest{Text: "hello", ClientID: inboxID}).digest() != "e086714acf38929e0f5253fdf40e8815c8f4c18efac2cb520ecf5cfa944a4678" {
		t.Fatal("empty capsule fields changed legacy receipt digest")
	}
	f, _ := githubFixture(t)
	projectStore.list[0].Machine, projectStore.list[0].Cwd = "win", "C:/repo/project"
	b := chatRequest{ClientID: inboxID, Text: "继续", ProjectID: "p", FileMachine: "hub"}
	first := f.post(t, "say", b, 200)
	f.machine.Online = false
	if got := f.post(t, "say", b, 200); !reflect.DeepEqual(got, first) {
		t.Fatal(got)
	}
	projectStore.list = nil
	if got := f.post(t, "say", b, 200); !reflect.DeepEqual(got, first) {
		t.Fatal(got)
	}
	b.Cwd = "C:/repo/other"
	f.post(t, "say", b, 409)
	b.Cwd, b.GitHubRepo = "", "org/repo"
	f.post(t, "say", b, 409)
	b.GitHubRepo, b.Branch = "", "dev"
	f.post(t, "say", b, 409)
	st, err := loadState(f.sp.db, f.hub.home)
	if err != nil || len(st.Entries) != 1 || len(st.Triggers) != 1 || st.Entries[0].Text != b.Text || st.Entries[0].Machine != "hub" || !strings.Contains(st.Triggers[0].Text, `--machine win --cwd "C:/repo/project"`) {
		t.Fatal("receipt or project pin lost", err)
	}

	b2 := chatRequest{ClientID: strings.Repeat("b", 32), Text: "切换分支", GitHubRepo: "org/repo", Branch: "feat/a"}
	first2 := f.post(t, "say", b2, 200)
	if got := f.post(t, "say", b2, 200); !reflect.DeepEqual(got, first2) {
		t.Fatal(got)
	}
	b2.Branch = "feat/b"
	f.post(t, "say", b2, 409)
}
