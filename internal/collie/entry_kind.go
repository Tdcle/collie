package collie

import (
	"database/sql"
	"regexp"
	"strings"
	"time"
)

var eventTextKindRe = regexp.MustCompile(`^(?:正在启动|续上|续派至)\s+[^：\r\n]*?（(codex|agy|antigravity|claude|gemini)(?:\s*@[^）]*)?）：`)

func normalizeEntryAgentKind(raw string) string {
	k := normSessionKind(raw)
	if canon := kinds[k]; canon != "" {
		return canon
	}
	if k == "gemini" {
		return "gemini"
	}
	return ""
}

func kindFromExternalID(id string) string {
	local, _ := split(strings.TrimSpace(id))
	switch {
	case strings.HasPrefix(local, "cx-"):
		return "codex"
	case strings.HasPrefix(local, "ag-"):
		return "agy"
	case strings.HasPrefix(local, "cl-"), strings.HasPrefix(local, "cd-"):
		return "claude"
	case strings.HasPrefix(local, "gm-"):
		return "gemini"
	default:
		return ""
	}
}

func kindFromEventText(text string) string {
	m := eventTextKindRe.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) < 2 {
		return ""
	}
	return normalizeEntryAgentKind(m[1])
}

func isWorkerEventRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return ref != "" && ref != routerName &&
		!strings.HasPrefix(ref, "h:") &&
		!strings.HasPrefix(ref, "x:") &&
		!strings.HasPrefix(ref, "p:")
}

func (sp *Super) workerKindByPaneLocked(paneID string) string {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" || sp == nil || sp.st == nil {
		return ""
	}
	for _, w := range sp.st.Workers {
		if w != nil && w.PaneID == paneID {
			return normalizeEntryAgentKind(w.Kind)
		}
	}
	return ""
}

func (sp *Super) eventEntryKindLocked(e *Entry) string {
	if e == nil || e.Role != "event" {
		return ""
	}
	if e.Kind != "" {
		return normalizeEntryAgentKind(e.Kind)
	}
	ref := strings.TrimSpace(e.Ref)
	if ref == "" || ref == routerName || strings.HasPrefix(ref, "h:") {
		return ""
	}
	if strings.HasPrefix(ref, "x:") {
		return firstNonEmpty(kindFromExternalID(strings.TrimPrefix(ref, "x:")), kindFromEventText(e.Text))
	}
	if strings.HasPrefix(ref, "p:") {
		return firstNonEmpty(sp.workerKindByPaneLocked(strings.TrimPrefix(ref, "p:")), kindFromEventText(e.Text))
	}
	if k := kindFromEventText(e.Text); k != "" {
		return k
	}
	if sp != nil && sp.st != nil {
		if w := sp.st.Workers[ref]; w != nil {
			return normalizeEntryAgentKind(w.Kind)
		}
	}
	return ""
}

func isWorkerQuote(e *Entry) bool {
	return e != nil && e.Role == "collie" && e.Re != nil && e.Re.Entry == "" &&
		strings.TrimSpace(e.Re.Worker) != "" && strings.TrimSpace(e.Re.Worker) != routerName
}

// fillEntryKindsInMemoryLocked enriches fresh *Entry copies in chronological order
// without mutating sp.st.Entries or any shared *Quote struct.
func (sp *Super) fillEntryKindsInMemoryLocked(entries []*Entry) bool {
	if sp == nil || sp.st == nil || len(entries) == 0 {
		return false
	}
	var firstID int64
	var firstAt time.Time
	for _, e := range entries {
		if e != nil {
			firstID = idNum(e.ID)
			firstAt = e.At
			break
		}
	}
	seenByWorker := map[string]string{}
	for _, x := range sp.st.Entries {
		if x == nil || x.Role != "event" {
			continue
		}
		if firstID > 0 {
			xID := idNum(x.ID)
			if xID <= 0 || xID >= firstID {
				continue
			}
		} else if !firstAt.IsZero() && (x.At.IsZero() || !x.At.Before(firstAt)) {
			continue
		}
		ref := strings.TrimSpace(x.Ref)
		if !isWorkerEventRef(ref) {
			continue
		}
		if k := firstNonEmpty(normalizeEntryAgentKind(x.Kind), kindFromEventText(x.Text)); k != "" {
			seenByWorker[ref] = k
		}
	}

	resolveFromWorker := func(name string, at time.Time) (string, bool) {
		if w := sp.st.Workers[name]; w != nil {
			if k := normalizeEntryAgentKind(w.Kind); k != "" {
				if !at.IsZero() && !w.CreatedAt.IsZero() && at.Before(w.CreatedAt.Add(-5*time.Minute)) {
					// Worker name was reused later; let SQLite task_attempts resolve the historical incarnation.
					return "", true
				}
				return k, false
			}
		}
		return "", true
	}

	needDB := false
	for _, e := range entries {
		if e == nil {
			continue
		}
		if e.Role == "event" {
			ref := strings.TrimSpace(e.Ref)
			if e.Kind != "" {
				e.Kind = normalizeEntryAgentKind(e.Kind)
				if isWorkerEventRef(ref) && e.Kind != "" {
					seenByWorker[ref] = e.Kind
				}
				continue
			}
			if ref == "" || ref == routerName || strings.HasPrefix(ref, "h:") {
				continue
			}
			if strings.HasPrefix(ref, "x:") {
				e.Kind = firstNonEmpty(kindFromExternalID(strings.TrimPrefix(ref, "x:")), kindFromEventText(e.Text))
				continue
			}
			if strings.HasPrefix(ref, "p:") {
				e.Kind = firstNonEmpty(sp.workerKindByPaneLocked(strings.TrimPrefix(ref, "p:")), kindFromEventText(e.Text))
				continue
			}
			if k := kindFromEventText(e.Text); k != "" {
				e.Kind = k
				seenByWorker[ref] = k
				continue
			}
			if k := seenByWorker[ref]; k != "" {
				e.Kind = k
				continue
			}
			k, miss := resolveFromWorker(ref, e.At)
			if k != "" {
				e.Kind = k
			} else if miss {
				needDB = true
			}
			continue
		}
		if isWorkerQuote(e) {
			if e.Re.Kind != "" {
				if norm := normalizeEntryAgentKind(e.Re.Kind); norm != e.Re.Kind {
					q := *e.Re
					q.Kind = norm
					e.Re = &q
				}
				continue
			}
			name := strings.TrimSpace(e.Re.Worker)
			if k := seenByWorker[name]; k != "" {
				q := *e.Re
				q.Kind = k
				e.Re = &q
				continue
			}
			k, miss := resolveFromWorker(name, e.At)
			if k != "" {
				q := *e.Re
				q.Kind = k
				e.Re = &q
			} else if miss {
				needDB = true
			}
		}
	}
	return needDB
}

type attemptKindRow struct {
	kind      string
	startedAt int64
}

// fillEntryKindsFromStore resolves historical worker kinds from SQLite without holding sp.mu.
func (sp *Super) fillEntryKindsFromStore(db *sql.DB, entries []*Entry) {
	if db == nil || len(entries) == 0 {
		return
	}
	needSet := map[string]struct{}{}
	var names []string
	addName := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := needSet[name]; !ok {
			needSet[name] = struct{}{}
			names = append(names, name)
		}
	}
	for _, e := range entries {
		if e == nil {
			continue
		}
		if e.Role == "event" && e.Kind == "" && isWorkerEventRef(e.Ref) {
			addName(e.Ref)
		} else if isWorkerQuote(e) && e.Re.Kind == "" {
			addName(e.Re.Worker)
		}
	}
	if len(names) == 0 {
		return
	}

	placeholders := strings.Repeat("?,", len(names))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(names))
	for i, name := range names {
		args[i] = name
	}

	attemptsByWorker := map[string][]attemptKindRow{}
	if rows, err := db.Query(
		`SELECT worker_name, engine, started_at FROM task_attempts WHERE worker_name IN (`+placeholders+`) ORDER BY started_at ASC`,
		args...,
	); err == nil {
		for rows.Next() {
			var workerName, engine string
			var startedAt int64
			if rows.Scan(&workerName, &engine, &startedAt) == nil {
				if k := normalizeEntryAgentKind(engine); k != "" {
					attemptsByWorker[workerName] = append(attemptsByWorker[workerName], attemptKindRow{
						kind:      k,
						startedAt: startedAt,
					})
				}
			}
		}
		rows.Close()
	}

	workerKindByName := map[string]string{}
	if rows, err := db.Query(
		`SELECT name, COALESCE(json_extract(data, '$.kind'), '') FROM workers WHERE name IN (`+placeholders+`)`,
		args...,
	); err == nil {
		for rows.Next() {
			var name, rawKind string
			if rows.Scan(&name, &rawKind) == nil {
				if k := normalizeEntryAgentKind(rawKind); k != "" {
					workerKindByName[name] = k
				}
			}
		}
		rows.Close()
	}

	resolve := func(name string, at time.Time) string {
		if list := attemptsByWorker[name]; len(list) > 0 {
			if !at.IsZero() {
				cutoff := at.UnixMilli() + 60_000
				matched := ""
				for _, row := range list {
					if row.startedAt <= cutoff {
						matched = row.kind
					} else {
						break
					}
				}
				if matched != "" {
					return matched
				}
				return list[0].kind
			}
			return list[len(list)-1].kind
		}
		return workerKindByName[name]
	}

	for _, e := range entries {
		if e == nil {
			continue
		}
		if e.Role == "event" && e.Kind == "" && isWorkerEventRef(e.Ref) {
			if k := resolve(strings.TrimSpace(e.Ref), e.At); k != "" {
				e.Kind = k
			}
		} else if isWorkerQuote(e) && e.Re.Kind == "" {
			if k := resolve(strings.TrimSpace(e.Re.Worker), e.At); k != "" {
				q := *e.Re
				q.Kind = k
				e.Re = &q
			}
		}
	}
}
