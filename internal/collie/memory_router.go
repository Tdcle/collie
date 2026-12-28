package collie

import (
	"encoding/json"
	"strings"
	"time"
)

// A rotation is not successful until a fresh engine opens. Retries belong
// to the original interaction and do not consume another observation slot.
type handoverWatch struct {
	ID, Session, Last string
	At                int64
	Turns             int
	Bad               bool
}

func (h *handoverWatch) complete(id, status string, human, retry bool) bool {
	if h.ID == "" || h.Turns >= 2 || id == "" || id == h.Last {
		return false
	}
	h.Last = id
	if !retry {
		h.Turns++
	}
	h.Bad = h.Bad || retry || status == "failed" || status == "interrupted" && !human
	return true
}

func (sp *Super) resumeWatch(session string) handoverWatch {
	var h handoverWatch
	var raw string
	if session != "" && sp.readDB() != nil && sp.readDB().QueryRow(`SELECT data FROM memory_obs
 WHERE kind='handover' AND at>coalesce((SELECT at FROM memory_obs WHERE k='gap/router'),0)
 ORDER BY at DESC,rowid DESC LIMIT 1`).Scan(&raw) == nil &&
		json.Unmarshal([]byte(raw), &h) == nil && h.Session == session && h.Turns < 2 {
		return h
	}
	return handoverWatch{}
}

func (sp *Super) saveWatch(h handoverWatch) {
	if h.ID != "" {
		sp.observe("handover", h.ID, h.At, h)
	}
}

func (re *routerEngineState) noteReads(v *ToolActivity) []string {
	id := toolID(v)
	t := extractMemoryTool(v)
	t.merge(re.noteTools[id])
	if v.Phase != "completed" && v.Phase != "failed" {
		if t.Read {
			if re.noteTools == nil {
				re.noteTools = map[string]memoryTool{}
			}
			re.noteTools[id] = *t
		}
		return nil
	}
	delete(re.noteTools, id)
	if v.Phase != "completed" || !t.Read || t.Failed {
		return nil
	}
	var reads []string
	for _, p := range t.Paths {
		rel := observedPath(re.Cwd, p)
		if name, ok := strings.CutPrefix(rel, "memory/notes/"); ok && topicNote(name) {
			reads = append(reads, "notes/"+name)
		}
	}
	return reads
}

func (sp *Super) recordRouterObservations(reads []string, gap bool, watch handoverWatch) {
	at := time.Now().UnixMilli()
	if gap {
		sp.observe("gap", "router", at, true)
	}
	for _, name := range reads {
		sp.observe("read", name, at, name)
	}
	sp.saveWatch(watch)
}
