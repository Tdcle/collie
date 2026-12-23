package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Generation is the order in which the hub claimed dispatches. Keep terminal
// claims so a late acceptance cannot resurrect an older generation.
const sidebarWatchSchema = `
CREATE TABLE IF NOT EXISTS sidebar_claims (
 gen INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, target TEXT NOT NULL, thread TEXT NOT NULL,
 anchor TEXT NOT NULL DEFAULT 'null', path TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT '',
 progress TEXT NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS sidebar_target_gen ON sidebar_claims(target,gen);
CREATE INDEX IF NOT EXISTS sidebar_active ON sidebar_claims(gen) WHERE state='active';`

func (s *Server) claimSidebar(id string, b sidebarSend, hash, status string) (bool, error) {
	tx, err := s.receipts.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO send_receipts(id,target,digest,preview,status) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		id, b.To, hash, clip(oneLine(stripLeadingTriggerRef(b.Text)), 120), status)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	_, err = tx.Exec("INSERT INTO sidebar_claims(id,target,thread) VALUES(?,?,?)", id, b.To, firstNonEmpty(b.Thread, mainThread))
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Server) receiptAnchor(id string) (*sidebarAnchor, error) {
	var raw, path string
	err := s.receipts.QueryRow("SELECT anchor,path FROM sidebar_claims WHERE id=?", id).Scan(&raw, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a *sidebarAnchor
	if err = json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	if a != nil {
		a.path = path
	}
	return a, nil
}

func (s *Server) finishSidebar(v sendReceipt, before string) (bool, error) {
	tx, err := s.receipts.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE send_receipts SET status=?,detail=? WHERE id=? AND status=?", v.Status, v.Detail, v.ID, before)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if v.Status != "accepted" {
		return true, tx.Commit()
	}
	raw, err := json.Marshal(v.Watch)
	if err != nil {
		return false, err
	}
	state, path := "unobservable", ""
	progress := sidebarProgress{LastProgress: time.Now()}
	if v.Watch != nil {
		state = "active"
		path = v.Watch.path
		progress.Cursor = v.Watch.Cursor
	}
	if s.node {
		state = "receiver"
	}
	data, _ := json.Marshal(progress)
	// A pre-upgrade in-flight receipt can still reconcile. It has no claim
	// generation or original thread, so it cannot displace a newer dispatch.
	_, err = tx.Exec(`UPDATE sidebar_claims SET anchor=?,path=?,progress=?,state=CASE WHEN EXISTS(
 SELECT 1 FROM sidebar_claims newer WHERE newer.target=sidebar_claims.target AND newer.gen>sidebar_claims.gen AND newer.state!='')
 THEN 'superseded' ELSE ? END WHERE id=?`, string(raw), path, string(data), state, v.ID)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(`UPDATE sidebar_claims SET state='superseded' WHERE target=? AND state='active' AND gen<(SELECT gen FROM sidebar_claims WHERE id=?)`, v.To, v.ID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (v sendReceipt) respond(w http.ResponseWriter, legacy bool) {
	if !legacy {
		v.write(w)
		return
	}
	switch v.Status {
	case "queued":
		writeJSON(w, 202, map[string]string{"trigger": v.Detail, "note": "queued; delivered when the worker is free"})
	case "accepted":
		out := map[string]any{"ok": true, "id": v.ID}
		if strings.Contains(v.To, ":") {
			out["pane_id"] = v.To
		}
		writeJSON(w, 200, out)
	case "rejected":
		writeJSON(w, 409, map[string]string{"error": v.Detail})
	default:
		writeJSON(w, 502, map[string]string{"error": firstNonEmpty(v.Detail, "submission unconfirmed"), "id": v.ID})
	}
}

type sidebarProgress struct {
	Cursor                                sidebarCursor
	Owned, Busy, Ended, UserSeen          bool
	Final, ObservedTurn                   string
	IdleSince, LastIdlePoll, LastProgress time.Time
	Missing                               int
}
type sidebarJob struct {
	ID, Target, Thread string
	Anchor             sidebarAnchor
	Progress           sidebarProgress
}

func (p *sidebarProgress) advance(a sidebarAnchor, s sidebarSample, now time.Time) string {
	if s.Status == "ambiguous" {
		return "ambiguous"
	}
	if s.Status == "replaced" {
		return "superseded"
	}
	if s.Status == "missing" {
		s.Records = nil
		p.Missing++
		if p.Missing >= 3 {
			return "exited"
		}
	} else {
		p.Missing = 0
	}
	for _, r := range s.Records {
		switch r.Kind {
		case "start":
			if p.Ended {
				return "completed"
			}
			if p.Owned && p.ObservedTurn != r.Turn && (a.Turn == "" || a.Turn != r.Turn) {
				return "ambiguous"
			}
			p.ObservedTurn = r.Turn
			if a.Turn != "" && r.Turn == a.Turn {
				p.Owned = true
				p.Busy = true
			}
		case "user":
			if p.Ended {
				return "completed"
			}
			if r.Value != a.Input || p.UserSeen {
				return "ambiguous"
			}
			if a.Turn != "" && p.ObservedTurn != "" && a.Turn != p.ObservedTurn {
				return "ambiguous"
			}
			p.Owned = true
			p.UserSeen = true
		case "end", "abort":
			if r.Turn != "" && (a.Turn != "" && r.Turn != a.Turn || p.ObservedTurn != "" && p.ObservedTurn != r.Turn) {
				continue
			}
			if a.Turn != "" && r.Turn == a.Turn {
				p.Owned = true
			}
			if !p.Owned {
				continue
			}
			if r.Kind == "abort" {
				p.Final = ""
				return "aborted"
			}
			if r.Value != "" {
				p.Final = r.Value
			}
			p.Ended = true
		case "error":
			if p.Owned {
				p.Final = r.Value
				return "error"
			}
		case "final":
			if p.Owned {
				p.Final = r.Value
			}
		case "activity", "ask":
			if p.Owned {
				p.Final = ""
				p.Ended = false
			}
		}
	}
	if s.Cursor.Offset != p.Cursor.Offset && p.Owned {
		p.LastProgress = now
		p.IdleSince = time.Time{}
	}
	p.Cursor = s.Cursor
	if p.Owned && s.Status == "working" && !p.Busy {
		p.Busy = true
		p.LastProgress = now
	}
	if !s.More && p.Owned && s.Status != "blocked" && s.Status != "waiting" && s.Status != "partial" && s.Status != "unavailable" && s.Status != "missing" {
		if p.Ended {
			return "completed"
		}
		if s.Status == "idle" || s.Status == "done" {
			if p.Final != "" {
				return "completed"
			}
			if p.Busy {
				gap := now.Sub(p.LastIdlePoll)
				p.LastIdlePoll = now
				if p.IdleSince.IsZero() || gap > 12*time.Second {
					p.IdleSince = now
				} else if now.Sub(p.IdleSince) >= 5*time.Second {
					return "completed"
				}
			}
		} else {
			p.IdleSince = time.Time{}
		}
	} else {
		p.IdleSince = time.Time{}
	}
	if now.Sub(p.LastProgress) >= time.Hour {
		return "unconfirmed"
	}
	return ""
}

func (s *Server) sidebarJobs() ([]sidebarJob, error) {
	rows, err := s.receipts.Query("SELECT id,target,thread,anchor,path,progress FROM sidebar_claims WHERE state='active' ORDER BY gen")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []sidebarJob
	for rows.Next() {
		var j sidebarJob
		var a, p, path string
		if err = rows.Scan(&j.ID, &j.Target, &j.Thread, &a, &path, &p); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(a), &j.Anchor); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(p), &j.Progress); err != nil {
			return nil, err
		}
		j.Anchor.path = path
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Server) pollSidebar(ctx context.Context, j sidebarJob) (sidebarSample, error) {
	local, machine := split(j.Target)
	c := j.Progress.Cursor
	if machine == "" {
		return s.sampleSidebar(ctx, local, &j.Anchor, c), nil
	}
	client, err := s.fleet.Client(machine)
	if err != nil {
		return sidebarSample{}, err
	}
	q := url.Values{"observe": {"1"}, "offset": {strconv.FormatInt(c.Offset, 10)}, "check": {c.Check}, "partial": {strconv.FormatBool(c.Partial)}}
	resp, err := nodeSendRequest(ctx, client, "GET", "/api/sidebar/sends/"+j.ID+"?"+q.Encode(), nil)
	if err != nil {
		return sidebarSample{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return sidebarSample{}, fmt.Errorf("observe: HTTP %d", resp.StatusCode)
	}
	var out struct {
		*sidebarSample
		Cursor *sidebarCursor
	}
	page := sidebarSample{}
	out.sidebarSample = &page
	if err = json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&out); err != nil {
		return page, err
	}
	if out.Cursor == nil || out.Cursor.Offset < c.Offset {
		return page, errors.New("node observation unavailable")
	}
	page.Cursor = *out.Cursor
	return page, nil
}

func (sp *Super) runSidebarWatches(ctx context.Context) {
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sp.scanSidebarWatches(ctx)
		}
	}
}
func (sp *Super) scanSidebarWatches(ctx context.Context) {
	jobs, err := sp.s.sidebarJobs()
	if err != nil {
		log.Printf("sidebar watches: %v", err)
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Add(1)
		go func(j sidebarJob) {
			defer wg.Done()
			defer func() { <-slots }()
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			p, err := sp.s.pollSidebar(pctx, j)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				p = sidebarSample{Cursor: j.Progress.Cursor, Status: "unavailable"}
			}
			prev := j.Progress
			state := j.Progress.advance(j.Anchor, p, time.Now())
			if state == "" && prev == j.Progress {
				return
			}
			if err := sp.saveSidebarObservation(j, state); err != nil {
				log.Printf("sidebar watch %s: %v", j.ID, err)
			}
		}(job)
	}
	wg.Wait()
}

func (sp *Super) saveSidebarObservation(j sidebarJob, state string) error {
	db := sp.s.receipts
	raw, err := json.Marshal(j.Progress)
	if err != nil {
		return err
	}
	switch state {
	case "completed", "error", "exited", "aborted":
	default:
		if state == "" {
			state = "active"
		}
		_, err = db.Exec("UPDATE sidebar_claims SET state=?,progress=? WHERE id=? AND state='active'", state, string(raw), j.ID)
		return err
	}
	ref := "x:" + j.Target
	if strings.Contains(j.Target, ":") {
		ref = "p:" + j.Target
	}
	title := firstNonEmpty(j.Anchor.Title, j.Target)
	payload := fmt.Sprintf("Sidebar dispatch %s · %s (%s) · %s", j.ID, title, j.Target, state)
	if j.Progress.Final != "" {
		payload += "\nFinal reply:\n" + clip(j.Progress.Final, 1200)
	} else {
		payload += "\nNo final reply captured."
	}

	// Share the snapshot order with flush and chat. Reserve the ID, but
	// publish neither trigger nor thread until the receipt commits.
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	before, rev := sp.st.Seq, sp.snapshotRev.Load()
	draft := &Super{st: sp.st.flushSnapshot(&stateDelta{threads: map[string]bool{j.Thread: true}})}
	t := draft.ingestLocked("system", j.Thread, j.Target, payload, "sidebar-turn:"+j.ID, routerName, ref)
	sp.st.Seq = draft.st.Seq
	sp.mu.Unlock()
	committed := false
	defer func() {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if !committed {
			if sp.st.Seq == draft.st.Seq {
				sp.st.Seq = before
			}
			return
		}
		sp.publishTriggerLocked(t, before)
		if sp.snapshotRev.Load() != rev {
			sp.markThreadDirtyLocked(t.Thread)
		}
		sp.wakeEngineLocked(routerName)
		sp.wakeSubscribersLocked()
	}()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE sidebar_claims SET state=?,progress=? WHERE id=? AND state='active'", state, string(raw), j.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM triggers WHERE key=?)", t.Key).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return tx.Commit()
	}
	trig, _ := json.Marshal(t)
	thread := draft.st.Threads[t.Thread]
	threadJSON, _ := json.Marshal(thread)
	if _, err = tx.Exec("INSERT INTO triggers(id,n,at,status,source,thread,key,data) VALUES(?,?,?,?,?,?,?,?)", t.ID, idNum(t.ID), t.At.Unix(), t.Status, t.Source, t.Thread, t.Key, string(trig)); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO threads(id,last_at,data) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET last_at=excluded.last_at,data=excluded.data`, thread.ID, thread.LastAt.Unix(), string(threadJSON)); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO kv(k,v) VALUES('seq',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v WHERE CAST(excluded.v AS INTEGER)>=CAST(kv.v AS INTEGER)`, strconv.Itoa(draft.st.Seq)); err != nil {
		return err
	}
	err = tx.Commit()
	committed = err == nil
	return err
}
