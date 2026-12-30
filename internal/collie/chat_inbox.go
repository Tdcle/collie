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
	"time"
)

type chatRequest struct {
	githubDispatch bool   // Hub-generated context only. Never accepted from /say.
	ProjectID      string `json:"project_id"`
	ClientID       string `json:"client_id"`
	Text           string `json:"text"`
	Machine        string `json:"machine"` // one-off dispatch computer override; "" = auto
	Cwd            string `json:"cwd,omitempty"`
	GitHubRepo     string `json:"github_repo,omitempty"`
	Branch         string `json:"branch,omitempty"`
	FileMachine    string `json:"file_machine,omitempty"` // machine holding uploaded attachments ("hub" or remote machine ID)
	Kind           string `json:"kind"`                   // one-off dispatch agent override; "" = auto
	Model          string `json:"model"`                  // one-off dispatch model override; "" = auto
	Effort         string `json:"effort"`                 // one-off dispatch effort override; "" = auto
	Override       bool   `json:"override"`               // true when selected via one-off composer bar
	Re             string `json:"re"`                     // original chat entry ID
	QuoteText      string `json:"quote_text"`
}

var errChatConflict = errors.New("发送标识已用于其他消息")

type chatReceipt struct{ clientID, digest, entry, trigger string }

func (c chatReceipt) response() map[string]string {
	return map[string]string{"entry": c.entry, "trigger": c.trigger}
}
func (b chatRequest) digest() string {
	raw, _ := json.Marshal(b)
	if b.githubDispatch {
		raw = append([]byte("github:"), raw...)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// The database is the sole receipt authority, even inside the live window.
func (sp *Super) chatReceipt(ctx context.Context, b chatRequest) (*chatReceipt, error) {
	c := &chatReceipt{clientID: b.ClientID}
	err := sp.readDB().QueryRowContext(ctx, `SELECT digest,entry_id,trigger_id FROM chat_receipts WHERE client_id=?`, b.ClientID).Scan(&c.digest, &c.entry, &c.trigger)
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
	err = sp.readDB().QueryRowContext(ctx, `SELECT data FROM entries WHERE json_extract(data,'$.client_id')=? LIMIT 1`, b.ClientID).Scan(&raw)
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
	err = sp.readDB().QueryRowContext(ctx, `SELECT id FROM triggers WHERE source='chat' AND json_extract(data,'$.ref')=? LIMIT 1`, e.ID).Scan(&c.trigger)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	return c, nil
}

func (sp *Super) chatEntry(ctx context.Context, id string) *Entry {
	if id == "" {
		return nil
	}
	var e Entry
	sp.mu.Lock()
	i := sp.entryIndexLocked(id)
	if i >= 0 {
		e = *sp.st.Entries[i]
	}
	sp.mu.Unlock()
	if i < 0 {
		var raw []byte
		db := sp.readDB()
		if db == nil || db.QueryRowContext(ctx, "SELECT data FROM entries WHERE id=?", id).Scan(&raw) != nil || json.Unmarshal(raw, &e) != nil {
			return nil
		}
	}
	return &e
}

func (sp *Super) chatQuote(ctx context.Context, id string) *Quote {
	e := sp.chatEntry(ctx, id)
	if e == nil || e.Role != "collie" {
		return nil
	}
	return &Quote{Entry: id, Who: "Collie", Text: clip(e.Text, 600)}
}

// Stage just the mutable chat projection. No subscribers, shared dirty sets or
// notifications participate until the transaction has committed.
func (sp *Super) commitChatLocked(b chatRequest, re *Quote, text string, projects []*Project) (*chatReceipt, error) {
	st := sp.st
	draft := &Super{st: &State{Seq: st.Seq, Dismissed: maps.Clone(st.Dismissed), Threads: map[string]*Thread{}}}
	if th := st.Threads[mainThread]; th != nil {
		cp := *th
		cp.Subscribers = slices.Clone(th.Subscribers)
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
	var decisions []string
	if !b.githubDispatch {
		decisions = draft.resolvePendingOnUserMessageLocked(e)
	}
	t := draft.ingestLocked("chat", mainThread, "you", text, "", "", e.ID)
	t.MemoryProject = b.ProjectID
	for _, p := range projects {
		t.MemoryHints = append(t.MemoryHints, p.ID)
	}
	c := &chatReceipt{b.ClientID, b.digest(), e.ID, t.ID}
	delta := draft.buildDeltaLocked()
	delta.chat = c
	// Reserve IDs while the detached draft commits. Other producers may
	// append entries to the live working set in the meantime.
	before, rev := st.Seq, sp.snapshotRev.Load()
	st.Seq = draft.st.Seq
	snapshot := draft.st.flushSnapshot(delta)
	sp.mu.Unlock()
	err := saveStateDelta(sp.db, snapshot, delta)
	sp.mu.Lock()
	if err != nil {
		if st.Seq == draft.st.Seq {
			st.Seq = before
		}
		return nil, err
	}
	for _, id := range decisions {
		if i := sp.entryIndexLocked(id); i >= 0 {
			old := st.Entries[i]
			if old.Pick == nil || old.Pick.State == PickStateReceded {
				old.Pick = draft.st.Entries[draft.entryIndexLocked(id)].Pick
				if st.Dismissed == nil {
					st.Dismissed = map[string]bool{}
				}
				st.Dismissed[id] = true
			}
		}
	}
	ei := len(st.Entries)
	for ei > 0 && idNum(st.Entries[ei-1].ID) > int64(before) {
		ei--
	}
	st.Entries = slices.Insert(st.Entries, ei, e)
	// The detached draft has no engine. Reset the live idle clock when
	// this human message becomes visible, even if it is drained immediately.
	if sp.routerEngine != nil {
		sp.routerEngine.idleSince = time.Time{}
	}
	sp.cancelRouterCoalesceLocked()
	sp.publishTriggerLocked(t, before)
	sp.wakeRouterTriggersLocked()
	if rev != sp.snapshotRev.Load() || st.Seq != draft.st.Seq {
		// The live projection may have advanced during the transaction.
		sp.markThreadDirtyLocked(mainThread)
		sp.markKVDirtyLocked("seq", "dismissed")
		for _, id := range decisions {
			sp.markEntryDirtyLocked(id)
		}
	}
	if !sp.dirty {
		st.trim()
	}
	if delta.full || len(delta.entries) > 0 || len(delta.workers) > 0 {
		sp.bumpNotebookRev()
	}
	sp.wakeSubscribersLocked()
	return c, nil
}

// Restore ID order if other producers appended during a staged commit.
func (sp *Super) publishTriggerLocked(t *Trigger, before int) {
	st := sp.st
	ti := len(st.Triggers)
	for ti > 0 && idNum(st.Triggers[ti-1].ID) > int64(before) {
		ti--
	}
	st.Triggers = slices.Insert(st.Triggers, ti, t)
	th := sp.threadLocked(t.Thread)
	if th.LastAt.Before(t.At) {
		th.LastAt = t.At
	}
	pos := len(th.Triggers)
	for pos > 0 && idNum(th.Triggers[pos-1]) > int64(before) {
		pos--
	}
	th.Triggers = slices.Insert(th.Triggers, pos, t.ID)
}
