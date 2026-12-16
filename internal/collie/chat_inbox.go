package collie

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type chatRequest struct {
	ProjectID   string `json:"project_id"`
	ClientID    string `json:"client_id"`
	Text        string `json:"text"`
	Machine     string `json:"machine"`                // one-off dispatch computer override; "" = auto
	FileMachine string `json:"file_machine,omitempty"` // machine holding uploaded attachments ("hub" or remote machine ID)
	Kind        string `json:"kind"`                   // one-off dispatch agent override; "" = auto
	Model       string `json:"model"`                  // one-off dispatch model override; "" = auto
	Effort      string `json:"effort"`                 // one-off dispatch effort override; "" = auto
	Override    bool   `json:"override"`               // true when selected via one-off composer bar
	Re          string `json:"re"`                     // original chat entry ID
	QuoteText   string `json:"quote_text"`
}

var errChatConflict = errors.New("发送标识已用于其他消息")

type chatReceipt struct{ clientID, digest, entry, trigger string }

func (c chatReceipt) response() map[string]string {
	return map[string]string{"entry": c.entry, "trigger": c.trigger}
}
func (b chatRequest) digest() string {
	raw, _ := json.Marshal(b)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// The database is the sole receipt authority, even inside the live window.
func (sp *Super) chatReceiptLocked(ctx context.Context, b chatRequest) (*chatReceipt, error) {
	c := &chatReceipt{clientID: b.ClientID}
	err := sp.db.QueryRowContext(ctx, `SELECT digest,entry_id,trigger_id FROM chat_receipts WHERE client_id=?`, b.ClientID).Scan(&c.digest, &c.entry, &c.trigger)
	if err == nil {
		if c.digest != b.digest() {
			return nil, errChatConflict
		}
		return c, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	// Pre-migration entries have no dispatch fingerprint. Compare the stored fields.
	var raw []byte
	err = sp.db.QueryRowContext(ctx, `SELECT data FROM entries WHERE json_extract(data,'$.client_id')=? LIMIT 1`, b.ClientID).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e Entry
	if err = json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	q := Quote{Entry: b.Re}
	q.selectExcerpt(b.QuoteText)
	if e.Text != b.Text || e.ProjectID != b.ProjectID || e.Re != nil && (e.Re.Entry != b.Re || e.Re.Excerpt != q.Excerpt || q.Excerpt && e.Re.Text != q.Text) {
		return nil, errChatConflict
	}
	c.entry = e.ID
	err = sp.db.QueryRowContext(ctx, `SELECT id FROM triggers WHERE source='chat' AND json_extract(data,'$.ref')=? LIMIT 1`, e.ID).Scan(&c.trigger)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	return c, nil
}

// Stage just the mutable chat projection. No subscribers, shared dirty sets or
// notifications participate until the transaction has committed.
func (sp *Super) commitChatLocked(b chatRequest, re *Quote, text string, projects []*Project) (*chatReceipt, error) {
	st := sp.st
	draft := &Super{st: &State{Seq: st.Seq, Dismissed: maps.Clone(st.Dismissed), Threads: map[string]*Thread{}}}
	if th := st.Threads[mainThread]; th != nil {
		cp := *th
		cp.Triggers = slices.Clone(th.Triggers)
		draft.st.Threads[mainThread] = &cp
	}
	for _, old := range st.Entries {
		cp := *old
		draft.st.Entries = append(draft.st.Entries, &cp)
	}
	e := draft.addEntryReLocked("user", mainThread, b.Text, "", "", re)
	e.ProjectID, e.ClientID = b.ProjectID, b.ClientID
	if fm := strings.TrimSpace(b.FileMachine); fm != "" {
		if fm == "local" {
			fm = "hub"
		}
		e.Machine = fm
	}
	decisions := draft.resolvePendingOnUserMessageLocked(e)
	for _, id := range decisions {
		draft.markEntryDirtyLocked(id)
		draft.markKVDirtyLocked("dismissed")
	}
	t := draft.ingestLocked("chat", mainThread, "you", text, "", "", e.ID)
	t.MemoryProject = b.ProjectID
	for _, p := range projects {
		t.MemoryHints = append(t.MemoryHints, p.ID)
	}
	c := &chatReceipt{b.ClientID, b.digest(), e.ID, t.ID}
	delta := draft.buildDeltaLocked()
	delta.full = false // resolvePending calls changed; only touched entries belong here.
	delta.chat = c
	if err := saveStateDelta(sp.db, draft.st, delta); err != nil {
		return nil, err
	}
	for i, old := range st.Entries {
		if delta.entries[old.ID] {
			old.Pick = draft.st.Entries[i].Pick
		}
	}
	st.Seq, st.Dismissed = draft.st.Seq, draft.st.Dismissed
	st.Entries = append(st.Entries, e)
	st.Triggers = append(st.Triggers, t)
	st.Threads[mainThread] = draft.st.Threads[mainThread]
	if !sp.dirty {
		st.trim()
	}
	sp.wakeSubscribersLocked()
	return c, nil
}
