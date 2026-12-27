package collie

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type listOptions struct {
	limit            int
	history, details bool
	project, status  string
}
type listTask struct {
	id, project, worker, attempt, schedule, review, ack string
	actualModel, actualEffort                           string
	requests                                            []string
}

func (sp *Super) listWork(opts listOptions) (string, error) {
	// Merge persisted history with newer in-memory workers by name. The
	// ledger is authoritative for pending cards, including detached attempts.
	workers := map[string]*Worker{}
	tasks := map[string]*listTask{}
	db := sp.readDB()
	if db != nil {
		err := loadRows(db, "SELECT data FROM workers", func(row *storedWorker) { w := row.historyView(); workers[w.Name] = w })
		if err != nil {
			return "", err
		}
		rows, e := db.Query(`SELECT t.task_id,t.project_id,coalesce(a.worker_name,''),t.latest_attempt_id,t.schedule_state,t.review_state,coalesce(a.ack_state,''),coalesce(a.actual_model,''),coalesce(a.actual_effort,''),coalesce(r.request_id,''),coalesce(r.version,0),coalesce(r.prompt,'')
 FROM tasks t LEFT JOIN task_attempts a ON a.attempt_id=t.latest_attempt_id
 LEFT JOIN task_requests r ON r.task_id=t.task_id AND r.status='open'
 ORDER BY t.updated_at DESC,r.created_at,r.request_id`)
		if e != nil {
			return "", e
		}
		for rows.Next() {
			var q listTask
			var id, text string
			var version int
			if e = rows.Scan(&q.id, &q.project, &q.worker, &q.attempt, &q.schedule, &q.review, &q.ack, &q.actualModel, &q.actualEffort, &id, &version, &text); e != nil {
				rows.Close()
				return "", e
			}
			if tasks[q.id] == nil {
				tasks[q.id] = &q
			}
			if id != "" {
				task := tasks[q.id]
				task.requests = append(task.requests, fmt.Sprintf("%s v%d %s", id, version, clip(firstLine(text), 48)))
			}
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return "", e
		}
	}
	sp.mu.Lock()
	for name, w := range sp.st.Workers {
		copy := *w
		workers[name] = &copy
	}
	var pending []PendingItem
	if opts.project == "" && !opts.history && opts.status == "" {
		pending = sp.pendingLocked(time.Now())
	}
	sp.mu.Unlock()
	var need, issues, live, history []string
	var ended []*Worker
	bound := map[string]bool{}
	for _, p := range pending {
		need = append(need, fmt.Sprintf("chat %s %s", p.ID, clip(p.Summary, 48)))
	}
	for _, q := range tasks {
		if opts.project != "" && opts.project != q.project || opts.history || opts.status != "" {
			continue
		}
		for _, req := range q.requests {
			need = append(need, firstNonEmpty(q.worker, q.id)+" request="+req)
		}
		if q.review == "submitted" {
			need = append(need, "review "+q.id+" "+q.worker)
		}
	}
	line := func(w *Worker) string {
		q := tasks[w.TaskID]
		modelID := w.ActualModel
		if modelID == "" && q != nil {
			modelID = q.actualModel
		}
		if modelID == "" && w.Run != nil {
			modelID = w.Run[0]
		}
		if modelID == "" {
			modelID = w.Model
		}
		modelTag := ""
		if modelID != "" {
			modelTag = " [" + modelID + "]"
		}
		prefix := fmt.Sprintf("%s %s@%s%s %s", w.Name, w.Kind, firstNonEmpty(w.Machine, "hub"), modelTag, w.Status)
		wtSuffix := ""
		if w.WorktreeRetained && w.WorktreeBranch != "" {
			wtSuffix = fmt.Sprintf(" [worktree=retained branch=%s]", w.WorktreeBranch)
		}
		if opts.details {
			detail := fmt.Sprintf("%s%s thread=%s task=%s attempt=%s cwd=%q\n    %s", prefix, wtSuffix, w.Thread, w.TaskID, w.AttemptID, w.Cwd, w.Task)
			if w.WorktreeRetained && w.WorktreeNote != "" {
				detail += "\n    " + w.WorktreeNote
			}
			return detail
		}
		text := w.Task
		if workerIssue(w) {
			text = firstNonEmpty(w.LastError, firstNonEmpty(w.Note, text))
		}
		return prefix + wtSuffix + " " + clip(firstLine(text), 48)
	}
	var active []*Worker
	for _, w := range workers {
		q := tasks[w.TaskID]
		project := ""
		if w.Identity != nil {
			project = w.Identity.ProjectID
		}
		if q != nil {
			project = firstNonEmpty(project, q.project)
			if q.attempt == w.AttemptID && !w.Ended {
				bound[q.id] = true
			}
		}
		if opts.project != "" && opts.project != project || opts.status != "" && opts.status != w.Status {
			continue
		}
		if w.Ended {
			ended = append(ended, w)
			continue
		}
		if !opts.history {
			active = append(active, w)
		}
	}
	newest := func(rows []*Worker) []*Worker {
		sort.Slice(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.CreatedAt.Equal(b.CreatedAt) {
				return a.Name < b.Name
			}
			return a.CreatedAt.After(b.CreatedAt)
		})
		if opts.limit > 0 && len(rows) > opts.limit {
			return rows[:opts.limit]
		}
		return rows
	}
	if opts.limit > 0 {
		active = newest(active)
	}
	for _, w := range active {
		q := tasks[w.TaskID]
		switch {
		case w.Status == "blocked" || w.ApprovalID != "" || q != nil && len(q.requests) > 0:
			need = append(need, line(w))
		case workerIssue(w) || q != nil && q.ack == "unconfirmed":
			issues = append(issues, line(w))
		default:
			live = append(live, line(w))
		}
	}
	if !opts.history && opts.status == "" {
		for _, q := range tasks {
			if bound[q.id] || q.schedule == "terminal" || opts.project != "" && q.project != opts.project {
				continue
			}
			issues = append(issues, fmt.Sprintf("%s %s %s (no live worker)", q.id, q.worker, q.schedule))
		}
	}
	totalEnded := len(ended)
	ended = newest(ended)
	var retainedWorktrees []string
	for _, w := range ended {
		if w.WorktreeRetained && w.WorktreePath != "" {
			hint := firstNonEmpty(w.WorktreeNote, worktreeRetainedHint(w.WorktreePath, w.WorktreeBranch, "retained"))
			retainedWorktrees = append(retainedWorktrees, fmt.Sprintf("%s branch=%s %s", w.Name, w.WorktreeBranch, hint))
		}
		if opts.history || workerIssue(w) && len(history) < 3 {
			history = append(history, line(w))
		}
	}
	var pendingProposals int
	if db != nil && !opts.history && opts.status == "" {
		_ = db.QueryRow("SELECT count(*) FROM project_memory_proposals WHERE status='pending' AND (?1='' OR project_id=?1)", opts.project).Scan(&pendingProposals)
	}
	var b strings.Builder
	if pendingProposals > 0 {
		fmt.Fprintf(&b, "待审项目记忆提案 %d 条 · 查看: collie project-memory proposals --status pending · 批量通过: collie project-memory approve --all --reason \"...\"\n", pendingProposals)
	}
	section := func(title string, lines []string) {
		fmt.Fprintf(&b, "%s (%d)\n", title, len(lines))
		for _, l := range lines {
			fmt.Fprintln(&b, "  "+l)
		}
	}
	if !opts.history {
		sort.Strings(need)
		sort.Strings(issues)
		sort.Strings(live)
		section("需答 / 待验", need)
		section("异常", issues)
		section("运行", live)
	}
	if opts.history {
		section("已结束", history)
	} else {
		fmt.Fprintf(&b, "已结束 %d · 最近异常 %d · list --history / --details\n", totalEnded, len(history))
		for _, l := range history {
			fmt.Fprintln(&b, "  "+l)
		}
	}
	if len(retainedWorktrees) > 0 {
		section("保留的 Worktree（含未提交或未合并改动）", retainedWorktrees)
	}
	return b.String(), nil
}

func workerIssue(w *Worker) bool {
	if w.LastError != "" || w.StartupFailed || w.MachineOffline && !w.Ended {
		return true
	}
	switch w.Status {
	case "unconfirmed", "failed", "error", "unknown", "retrying":
		return true
	case "gone":
		return !w.Stopped
	}
	return false
}
