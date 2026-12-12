package collie

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
)

const (
	batchCap   = "batch:v1"
	batchBytes = 4 << 20
)

type engineBatch struct {
	Page     EngineEventPage `json:"page"`
	Snapshot SessionSnapshot `json:"snapshot"`
	More     bool            `json:"more"`
}

func (h *EngineHandle) batch(ctx context.Context, q url.Values) (engineBatch, error) {
	var b engineBatch
	after, err := strconv.ParseUint(q.Get("after"), 10, 64)
	if err != nil {
		return b, err
	}
	b.Snapshot, err = h.Snapshot(ctx)
	if err != nil {
		return b, err
	}
	raw, err := json.Marshal(b.Snapshot)
	if err != nil {
		return b, err
	}
	remaining := batchBytes - len(raw) - 256
	h.mu.Lock()
	defer h.mu.Unlock()
	n := uint64(len(h.ring))
	if h.journalErr != nil {
		return b, h.journalErr
	}
	h.exposed = h.latest
	oldest := max(h.floor, h.latest-min(h.latest, n))
	if after > h.latest {
		return b, errors.New("engine cursor ahead")
	}
	b.Page.NextCursor = max(after, oldest)
	b.Page.Truncated = after < oldest
	for i := b.Page.NextCursor; i < h.latest; i++ {
		r := h.ring[i%n] // immutable event bytes, even when the ring slot is reused
		remaining -= len(r.Event) + 64
		if remaining < 0 {
			b.More = true
			break
		}
		b.Page.Records = append(b.Page.Records, r)
		b.Page.NextCursor = r.Cursor
	}
	if remaining < 0 && len(b.Page.Records) == 0 {
		return b, &engineHTTPError{413, "engine snapshot or record exceeds byte limit"}
	}
	select {
	case <-h.done:
		b.Page.Done = !b.More
	default:
	}
	return b, nil
}

func (sp *Super) fetchBatch(ctx context.Context, w Worker, cursor uint64) (EngineEventPage, SessionSnapshot, error) {
	var b engineBatch
	q := url.Values{"after": {strconv.FormatUint(cursor, 10)}}
	replay := sp.s.nodeSupports(w.Machine, replayCap)
	if replay {
		q.Set("replay", "1")
	}
	err := sp.s.engineCall(ctx, w, "batch", "", nil, &b, q)
	b.Page.replay = replay
	if err != nil {
		return EngineEventPage{}, SessionSnapshot{}, err
	}
	if b.Snapshot.SessionRef != w.engineRef() {
		return EngineEventPage{}, SessionSnapshot{}, errors.New("engine snapshot identity mismatch")
	}
	b.Page.more = b.More
	return b.Page, b.Snapshot, nil
}
