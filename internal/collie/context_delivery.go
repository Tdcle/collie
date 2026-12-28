package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	quietProjectMemoryReminderTurns = 8
	quietProjectTurnsKVKey          = "quiet_project_turns"
	maxBatchQueryRunes              = 2000
)

func (sp *Super) loadQuietProjectTurnsLocked() {
	if sp.quietProjectLoaded {
		return
	}
	sp.quietProjectLoaded = true
	if sp.quietProjectTurns == nil {
		sp.quietProjectTurns = map[string]int{}
	}
	if sp.db == nil {
		return
	}
	var raw string
	if err := sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, quietProjectTurnsKVKey).Scan(&raw); err != nil || strings.TrimSpace(raw) == "" {
		return
	}
	var saved map[string]int
	if err := json.Unmarshal([]byte(raw), &saved); err == nil && saved != nil {
		for k, v := range saved {
			if k != "" && v > 0 {
				sp.quietProjectTurns[k] = v
			}
		}
	}
}

func (sp *Super) saveQuietProjectTurnsLocked() {
	if sp.db == nil {
		return
	}
	if len(sp.quietProjectTurns) == 0 {
		_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, quietProjectTurnsKVKey)
		return
	}
	b, err := json.Marshal(sp.quietProjectTurns)
	if err != nil {
		return
	}
	_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, quietProjectTurnsKVKey, string(b))
}

func (sp *Super) resetQuietProjectTurns(projectID string) {
	if sp == nil || projectID == "" {
		return
	}
	sp.quietProjectMu.Lock()
	defer sp.quietProjectMu.Unlock()
	sp.loadQuietProjectTurnsLocked()
	if _, ok := sp.quietProjectTurns[projectID]; ok {
		delete(sp.quietProjectTurns, projectID)
		sp.saveQuietProjectTurnsLocked()
	}
}

func (sp *Super) recordQuietProjectTurn(projectID string) bool {
	if sp == nil || projectID == "" {
		return false
	}
	sp.quietProjectMu.Lock()
	defer sp.quietProjectMu.Unlock()
	sp.loadQuietProjectTurnsLocked()
	sp.quietProjectTurns[projectID]++
	triggered := false
	if sp.quietProjectTurns[projectID] >= quietProjectMemoryReminderTurns {
		delete(sp.quietProjectTurns, projectID)
		triggered = true
	}
	sp.saveQuietProjectTurnsLocked()
	return triggered
}

func (sp *Super) quietProjectTurnCount(projectID string) int {
	if sp == nil || projectID == "" {
		return 0
	}
	sp.quietProjectMu.Lock()
	defer sp.quietProjectMu.Unlock()
	sp.loadQuietProjectTurnsLocked()
	return sp.quietProjectTurns[projectID]
}

func quietProjectMemoryReminder(projectID string, isRouter bool, attemptID string) string {
	if isRouter {
		return fmt.Sprintf("\n[Project Memory Reminder] 项目 %s 已连续 %d 轮未更新项目记忆；仅当沉淀了全项目适用、跨会话长期有效的架构硬约束或高频避坑时（勿记单次改动流水账、局部 UI 细节或一次性测试命令），用 `collie project-memory write --project-id %s --section \"<章节>\" --append \"<要点>\"` 原子补记。\n", projectID, quietProjectMemoryReminderTurns, projectID)
	}
	if strings.TrimSpace(attemptID) == "" {
		return ""
	}
	return fmt.Sprintf("\n[Project Memory Reminder] 项目 %s 已连续 %d 轮未更新项目记忆；仅当沉淀了全项目适用、跨会话长期有效的架构硬约束或高频避坑时（勿提单次改动流水账、局部 UI 细节或一次性测试命令），用 `collie project-memory propose --project-id %s --attempt-id %s --base-rev <当前rev> --section \"<章节>\" --append \"<要点>\" --evidence \"<证据>\"` 提交提案。\n", projectID, quietProjectMemoryReminderTurns, projectID, attemptID)
}

func batchMemoryQuery(list []*Trigger) string {
	var parts []string
	totalRunes := 0
	for _, t := range list {
		if t == nil {
			continue
		}
		text := strings.TrimSpace(t.Text)
		if text == "" {
			continue
		}
		sepRunes := 0
		if len(parts) > 0 {
			sepRunes = 1
		}
		remaining := maxBatchQueryRunes - totalRunes - sepRunes
		if remaining <= 0 {
			break
		}
		runes := []rune(text)
		if len(runes) > remaining {
			parts = append(parts, string(runes[:remaining]))
			break
		}
		parts = append(parts, text)
		totalRunes += sepRunes + len(runes)
	}
	return strings.Join(parts, "\n")
}

func (sp *Super) workerMemoryBinding(w *Worker) (ProjectBinding, error) {
	if sp.s == nil || sp.s.sup == nil || sp.s.sup.db == nil {
		return ProjectBinding{}, nil
	}
	q := ProjectBindingQuery{TaskID: w.TaskID, Session: w.Session, Kind: w.Kind, Machine: w.Machine, Cwd: w.Cwd, Alias: baseOfPath(w.Cwd)}
	if w.Identity != nil {
		q.ProjectID = w.Identity.ProjectID
	}
	b, err := sp.s.ResolveProjectBinding(q)
	if err != nil || b.ProjectID == "" {
		return b, err
	}
	if w.TaskID != "" {
		var recorded string
		err := sp.db.QueryRow("SELECT project_id FROM tasks WHERE task_id=?", w.TaskID).Scan(&recorded)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ProjectBinding{}, err
		}
		if recorded != "" && recorded != b.ProjectID {
			return bindingCandidates([]string{recorded, b.ProjectID}, false), nil
		}
	}
	// A ledger identity cannot authorize memory from another computer or a
	// different registered checkout. Resolve the destination independently.
	for _, p := range sp.s.snapshotProjects() {
		if p.ID == b.ProjectID && p.Machine != w.Machine {
			return ProjectBinding{Ambiguous: true, Candidates: []string{b.ProjectID}, crossMachine: true}, nil
		}
	}
	dest, err := sp.s.ResolveProjectBinding(ProjectBindingQuery{Machine: w.Machine, Cwd: w.Cwd})
	if err != nil {
		return ProjectBinding{}, err
	}
	if dest.Ambiguous || dest.ProjectID != "" && dest.ProjectID != b.ProjectID {
		ids := append(dest.Candidates, b.ProjectID)
		if dest.ProjectID != "" {
			ids = append(ids, dest.ProjectID)
		}
		return bindingCandidates(ids, false), nil
	}
	return b, nil
}

type memoryDelivery struct {
	key, session, native string
	first                bool
	projectIntent        bool
	ContextRequest
}

func (sp *Super) memoryDelivery(target, pane, session string, list []*Trigger, w Worker, first bool, prompt string) (memoryDelivery, error) {
	d := memoryDelivery{first: first}
	d.Disabled = os.Getenv("COLLIE_DISABLE_PROJECT_INJECT") == "1"
	d.Router = target == routerName
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	d.Query = batchMemoryQuery(list)
	var err error
	if d.Router {
		d.session = "router/" + pane + "/" + session
		d.Binding, err = sp.routerMemoryBinding(list)
		for _, tr := range list {
			if tr.MemoryProject != "" || len(tr.MemoryHints) > 0 {
				d.projectIntent = true
			}
		}
	} else {
		d.session = "worker/" + w.AttemptID
		d.native = workerMemorySession(w)
		d.AttemptID = w.AttemptID
		if first {
			d.Brief = prompt
			if w.Role != "" && w.RoleNote != "" {
				d.RoleName = w.Role
				d.RoleNote = w.RoleNote
			}
		}
		d.ReviewOfTaskID = w.ReviewOfTaskID
		if w.ReworkMode != "" && first || (len(list) > 0 && strings.HasPrefix(list[0].Key, "rework/")) {
			d.Disabled = true
		}
		if w.Task != "" {
			if !first && d.Query != "" && d.Query != strings.TrimSpace(w.Task) {
				d.Query = batchMemoryQuery([]*Trigger{{Text: w.Task}, {Text: d.Query}})
			} else {
				d.Query = w.Task
			}
		}
		d.Binding, err = sp.workerMemoryBinding(&w)
		var machine Machine
		if sp.s != nil {
			machine = sp.s.projectMachine(w.Machine)
		}
		d.projectIntent = explicitProjectPath(w.Cwd, machine.Home)
		if err == nil && w.TaskID != "" && first && d.Binding.ProjectID != "" {
			var task Task
			task, err = sp.ledger.GetTask(w.TaskID)
			if w.ReviewOfTaskID == "" {
				d.Contract = task.DispatchContractV1
			}
			if w.ReviewOfTaskID != "" && task.ProjectID != d.Binding.ProjectID {
				d.Binding = ProjectBinding{}
			}
		}
	}
	d.key = d.session + "/" + strings.Join(ids, ",")
	if first && !d.Router && w.AttemptID != "" {
		d.key = "brief/" + w.AttemptID
	}
	return d, err
}

// A packet is pinned before transport and its version cursor advances only on
// acknowledgement. Both survive hub restarts and ambiguous node receipts.
func (sp *Super) prepareMemory(d memoryDelivery) (ContextPacket, error) {
	var pinned, raw string
	err := sp.db.QueryRow("SELECT project_id,packet FROM context_packets WHERE packet_key=?", d.key).Scan(&pinned, &raw)
	if err == nil {
		var p ContextPacket
		if err = json.Unmarshal([]byte(raw), &p); err != nil {
			return p, err
		}
		if !d.Disabled && (pinned == d.Binding.ProjectID || p.Match == "disabled") {
			return p, nil
		}
		// A binding change or the kill switch can suppress a reserved suffix.
		// Persist the suppression so acknowledgements describe the actual send.
		p = BuildContext(ContextRequest{Disabled: d.Disabled, Router: d.Router})
		if !d.Disabled {
			p.Match = "conflict"
			p.Conflict = true
		}
		safe, _ := json.Marshal(p)
		_, err = sp.db.Exec("UPDATE context_packets SET packet=?,versions='{}' WHERE packet_key=? AND delivered_at=0", string(safe), d.key)
		return p, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ContextPacket{}, err
	}
	project := d.Binding.ProjectID
	if project != "" && !d.Disabled {
		d.Documents, err = sp.ProjectMemoryDocs(project, false)
		if err != nil {
			return ContextPacket{}, err
		}
	}
	if !d.first || d.native != "" {
		d.Previous = map[string]int64{}
		var prev, partial string
		err = sp.db.QueryRow(`SELECT versions,coalesce(json_extract(packet,'$.Partial'),'{}') FROM context_packets WHERE (session_key=? OR (native_session<>'' AND native_session=?))
 AND project_id=? AND delivered_at>0 ORDER BY delivered_at DESC,rowid DESC LIMIT 1`, d.session, d.native, project).Scan(&prev, &partial)
		if err == nil {
			err = json.Unmarshal([]byte(prev), &d.Previous)
			if err == nil {
				err = json.Unmarshal([]byte(partial), &d.partial)
			}
		} else if errors.Is(err, sql.ErrNoRows) && d.Router {
			d.first = true
			d.Previous = nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ContextPacket{}, err
		}
	}
	p := BuildContext(d.ContextRequest)
	p.ProjectIntent = d.projectIntent || d.Binding.ProjectID != "" || d.Router && d.Binding.Ambiguous
	if project != "" && !d.Disabled && (d.Router || (d.ReviewOfTaskID == "" && d.AttemptID != "")) {
		if sp.recordQuietProjectTurn(project) {
			p.Text += quietProjectMemoryReminder(project, d.Router, d.AttemptID)
		}
	}
	versions := map[string]int64{}
	for k, v := range d.Previous {
		versions[k] = v
	}
	for _, src := range p.Sources {
		key := src.Layer + "/" + src.Slug
		if _, partial := p.Partial[key]; !partial {
			versions[key] = src.Rev
		}
	}
	ver, _ := json.Marshal(versions)
	data, _ := json.Marshal(p)
	// Concurrent preparations use the winner's original, never a rebuilt packet.
	err = sp.db.QueryRow(`INSERT INTO context_packets(packet_key,session_key,project_id,first_turn,packet,versions) VALUES(?,?,?,?,?,?)
 ON CONFLICT(packet_key) DO UPDATE SET packet_key=excluded.packet_key RETURNING project_id,packet`, d.key, d.session, project, d.first, string(data), string(ver)).Scan(&project, &raw)
	if err != nil {
		return ContextPacket{}, err
	}
	if project != d.Binding.ProjectID {
		return ContextPacket{Match: "conflict", Conflict: true}, nil
	}
	var pinnedPacket ContextPacket
	err = json.Unmarshal([]byte(raw), &pinnedPacket)
	return pinnedPacket, err
}

func workerMemorySession(w Worker) string {
	return canonicalSessionKey(w.Kind, w.Machine, w.Session)
}

// A default home or filesystem root alone carries no project intent. Recognize
// common remote home layouts even when a disconnected node has no metadata.
func explicitProjectPath(cwd, home string) bool {
	win := isWindowsPath(cwd) || isWindowsPath(home) || strings.HasPrefix(cwd, "//")
	if home == "" && strings.HasPrefix(strings.ReplaceAll(cwd, `\`, "/"), "~/") {
		// Resolve a home-relative checkout against a synthetic root when
		// older attempts have a cwd but no retained machine home.
		home = "/home/user"
	}
	key := projectPathKey(cwd, home, win)
	if key == "" || key == projectPathKey(home, home, win) {
		return false
	}
	path := strings.ToLower(strings.TrimRight(key, "/"))
	if path == "" || path == "/root" || (len(path) == 2 && path[1] == ':') {
		return false
	}
	// Match whole directories in the node's namespace, including older
	// attempts for which only the working directory is available.
	dir := path + "/"
	if strings.Contains(dir, "/.collie/router/") {
		return false
	}
	tempRoots := []string{"/tmp/", "/var/tmp/", "/private/tmp/", "/private/var/tmp/"}
	if win {
		if strings.Contains(dir, "/appdata/local/temp/") {
			return false
		}
		if len(dir) > 2 && dir[1] == ':' {
			dir = dir[2:]
		}
		tempRoots = []string{"/tmp/", "/temp/", "/windows/temp/"}
	}
	for _, root := range tempRoots {
		if strings.HasPrefix(dir, root) {
			return false
		}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if strings.HasPrefix(path, "//") && len(parts) <= 2 {
		return false
	}
	if len(parts) == 2 && (parts[0] == "home" || parts[0] == "users") {
		return false
	}
	if len(parts) == 3 && strings.HasSuffix(parts[0], ":") && parts[1] == "users" {
		return false
	}
	return true
}

func (sp *Super) acknowledgeMemory(key, native string) error {
	_, err := sp.db.Exec("UPDATE context_packets SET delivered_at=?,native_session=? WHERE packet_key=? AND delivered_at=0", time.Now().UnixMilli(), native, key)
	return err
}

func (sp *Super) pinWorkerMemory(w *Worker) error {
	d, err := sp.memoryDelivery(w.Name, w.PaneID, w.Session, []*Trigger{{Text: w.Task}}, *w, true, w.brief())
	if err != nil {
		return err
	}
	_, err = sp.prepareMemory(d)
	return err
}
