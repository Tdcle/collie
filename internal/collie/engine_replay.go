package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"
)

const replayCap = "replay:v1"
const replayGrace = 24 * time.Hour
const replaySchema = `
CREATE TABLE IF NOT EXISTS engine_replay(
 handle TEXT NOT NULL, epoch INTEGER NOT NULL, worker TEXT NOT NULL,
 cursor INTEGER NOT NULL, event BLOB NOT NULL, ack INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(handle,epoch,cursor));
CREATE INDEX IF NOT EXISTS replay_expiry ON engine_replay(ack) WHERE ack>0;
`

func protectedEvent(e EngineEvent) bool {
	switch e.engineKind() {
	case "inputRequest", "turnCompleted", "fault":
		return true
	}
	return false
}

func expireReplay(db *sql.DB, now time.Time) error {
	_, err := db.Exec("DELETE FROM engine_replay WHERE ack>0 AND ack<=?", now.Add(-replayGrace).UnixMilli())
	return err
}

// Acknowledge only durable Hub cursors. A repeated ACK never extends retention.
func ackReplay(db *sql.DB, ref SessionRef, cursor uint64) error {
	_, err := db.Exec("UPDATE engine_replay SET ack=? WHERE handle=? AND epoch=? AND worker=? AND cursor<=? AND ack=0", time.Now().UnixMilli(), ref.HandleID, ref.Epoch, ref.WorkerID, cursor)
	if err == nil {
		err = expireReplay(db, time.Now())
	}
	return err
}

// Send at most one sparse boundary per page. This keeps v1's invariant:
// only the first record may have a gap, and the next poll starts at it.
// A vanished process can still yield the last durable result, never a live handle.
func (s *Server) replayBatch(ctx context.Context, h *EngineHandle, ref SessionRef, q url.Values) (engineBatch, error) {
	var b engineBatch
	after, err := strconv.ParseUint(q.Get("after"), 10, 64)
	if err != nil {
		return b, err
	}
	if after > 0 {
		var pending bool
		if err = s.receipts.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM engine_replay WHERE handle=? AND epoch=? AND worker=? AND cursor<=? AND ack=0)", ref.HandleID, ref.Epoch, ref.WorkerID, after).Scan(&pending); err != nil {
			return b, err
		}
		if pending {
			if err = ackReplay(s.receipts, ref, after); err != nil {
				return b, err
			}
		}
	}
	if h != nil {
		b, err = h.batch(ctx, q)
		if err != nil || !b.Page.Truncated {
			return b, err
		}
	}
	var r EngineRecord
	var raw []byte
	err = s.receipts.QueryRowContext(ctx, "SELECT cursor,event FROM engine_replay WHERE handle=? AND epoch=? AND worker=? AND cursor>? ORDER BY cursor LIMIT 1", ref.HandleID, ref.Epoch, ref.WorkerID, after).Scan(&r.Cursor, &raw)
	if errors.Is(err, sql.ErrNoRows) && h != nil {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if h != nil && r.Cursor >= b.Page.Records[0].Cursor {
		return b, nil
	}
	e, err := UnmarshalEngineEvent(raw)
	if err != nil || !protectedEvent(e) {
		return b, errors.New("invalid recovery event")
	}
	if h == nil {
		b.Snapshot = SessionSnapshot{SessionRef: e.Header().SessionRef, Sequence: e.Header().Sequence, Closed: true}
		err = s.receipts.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM engine_replay WHERE handle=? AND epoch=? AND worker=? AND cursor>?)", ref.HandleID, ref.Epoch, ref.WorkerID, r.Cursor).Scan(&b.More)
		if err != nil {
			return b, err
		}
	} else {
		b.More = true
	}
	r.Event = raw
	b.Page = EngineEventPage{Records: []EngineRecord{r}, NextCursor: r.Cursor, Truncated: r.Cursor != after+1, Done: !b.More}
	if data, err := json.Marshal(b); err != nil || len(data) > batchBytes {
		return b, errors.New("oversized recovery batch")
	}
	return b, nil
}

type replayAck struct {
	SessionRef
	Cursor uint64 `json:"cursor"`
}

func (sp *Super) acknowledgePage(ctx context.Context, w Worker, p EngineEventPage) {
	if !p.replay || len(p.Records) == 0 {
		return
	}
	for _, r := range p.Records {
		var v struct{ Kind string }
		if json.Unmarshal(r.Event, &v) == nil && (v.Kind == "turnCompleted" || v.Kind == "inputRequest" || v.Kind == "fault") {
			// Losing this response is harmless. The next committed poll also acknowledges.
			_ = sp.s.engineCall(ctx, w, "ack", "", replayAck{w.engineRef(), p.NextCursor}, nil, nil)
			return
		}
	}
}

func (s *Server) reapReplay(ctx context.Context) {
	if s.receipts == nil {
		return
	}
	every := time.NewTicker(time.Hour)
	defer every.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-every.C:
			_ = expireReplay(s.receipts, now)
		}
	}
}
