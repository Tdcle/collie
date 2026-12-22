package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const reviewGrantFile = ".collie-memory-review"

var errMemoryPropose = errors.New("project memory propose requires a worker attempt identity; use commit for router/human updates")

func (s *Server) reviewGrant(machine string) string {
	return s.machineGrant("project-memory/review/", machine)
}

// The remote router receives a machine-bound review credential in its synced
// working directory. A paired worker token alone has proposal rights only.
func (s *Server) memoryReviewer(r *http.Request) (ProjectMemoryActor, bool) {
	master, d := s.identity(r)
	if master {
		return ProjectMemoryActor{"router", "hub"}, true
	}
	if d == nil {
		return ProjectMemoryActor{}, false
	}
	if d.Kind == "browser" {
		return ProjectMemoryActor{"human", d.ID}, true
	}
	if d.Kind == "machine" && s.activeRouterGrant(d.ID, "project-memory/review/", r.Header.Get("X-Collie-Memory-Review")) {
		return ProjectMemoryActor{"router", routerName + "@" + d.ID}, true
	}
	return ProjectMemoryActor{}, false
}

type memoryCommand struct {
	Project  string   `json:"project_id"`
	Layer    string   `json:"layer"`
	Slug     string   `json:"slug"`
	Content  string   `json:"content"`
	Base     int64    `json:"base_rev"`
	Task     string   `json:"task_id"`
	Attempt  string   `json:"attempt_id"`
	Worker   string   `json:"worker,omitempty"`
	Pane     string   `json:"pane,omitempty"`
	Evidence []string `json:"evidence_refs"`
	Proposal string   `json:"proposal_id"`
	Revision string   `json:"rev_id"`
	Reason   string   `json:"reason"`
	Force    bool     `json:"force"`
	All      bool     `json:"all,omitempty"`
	AutoBase bool     `json:"auto_base,omitempty"`
	Section  string   `json:"section,omitempty"`
	Append   string   `json:"append,omitempty"`
	Remove   string   `json:"remove,omitempty"`
}

func memoryAPIError(w http.ResponseWriter, err error) {
	code := 400
	switch {
	case errors.Is(err, errMemoryReview), errors.Is(err, errMemoryPropose):
		code = 403
	case errors.Is(err, sql.ErrNoRows):
		code = 404
	case errors.Is(err, ErrProjectMemoryConflict), errors.Is(err, ErrProjectMemoryRevertConflict):
		code = 409
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) memoryWorker(r *http.Request, c memoryCommand) (TaskAttempt, error) {
	action := r.PathValue("action")
	isWorkerWrite := action == "propose" || action == "write"
	identityErr := errMemoryReview
	if action == "propose" {
		identityErr = errMemoryPropose
	}
	master, d := s.identity(r)
	machine := ""
	if !master {
		if d == nil || d.Kind != "machine" {
			return TaskAttempt{}, identityErr
		}
		machine = d.ID
	}
	pane := join(c.Pane, machine)
	if c.Attempt == "" {
		if !isWorkerWrite {
			return TaskAttempt{}, errors.New("--attempt-id is required to read project memory as a worker")
		}
		if pane == "" && c.Worker == "" && c.Task == "" {
			return TaskAttempt{}, errors.New("cannot identify worker attempt; pass --attempt-id or --worker")
		}
		err := s.sup.readDB().QueryRowContext(r.Context(), `SELECT a.attempt_id FROM task_attempts a
 JOIN tasks t ON t.task_id=a.task_id AND t.latest_attempt_id=a.attempt_id
 WHERE a.machine=?1 AND a.ended_at=0 AND (?2='' OR a.pane_id=?2)
 AND (?3='' OR a.worker_name=?3) AND (?4='' OR a.task_id=?4)
 ORDER BY a.started_at DESC,a.rowid DESC LIMIT 1`, machine, pane, c.Worker, c.Task).Scan(&c.Attempt)
		if errors.Is(err, sql.ErrNoRows) {
			return TaskAttempt{}, errors.New("no active attempt matches this worker, pane and task; check --worker or supply --attempt-id")
		}
		if err != nil {
			return TaskAttempt{}, err
		}
	}
	a, err := s.sup.ledger.GetAttempt(c.Attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("unknown --attempt-id %q", c.Attempt)
	}
	if err != nil {
		return a, err
	}
	if a.Machine != machine {
		return a, identityErr
	}
	if pane != "" && a.PaneID != pane || c.Worker != "" && a.WorkerName != c.Worker {
		return a, errors.New("attempt does not match this worker or pane; check --attempt-id")
	}
	t, err := s.sup.ledger.GetTask(a.TaskID)
	if err != nil {
		return a, err
	}
	// Older tasks may lack a project_id. Resolve their recorded checkout and
	// session using the same destination checks as a prompt delivery.
	w := Worker{TaskID: a.TaskID, Machine: a.Machine, Kind: a.Engine, Session: a.NativeSessionID, Cwd: a.Cwd}
	s.sup.mu.Lock()
	if current := s.sup.st.Workers[a.WorkerName]; current != nil && current.AttemptID == a.AttemptID {
		w = *current
	}
	s.sup.mu.Unlock()
	bound, err := s.sup.workerMemoryBinding(&w)
	if err != nil {
		return a, err
	}
	if c.Project == "" || bound.ProjectID != c.Project || t.ProjectID != "" && c.Project != t.ProjectID || c.Task != "" && c.Task != a.TaskID {
		return a, errors.New("attempt does not belong to this project and task")
	}
	return a, nil
}

func (s *Server) memoryAction(w http.ResponseWriter, r *http.Request) {
	var c memoryCommand
	if !decode(w, r, &c) {
		return
	}
	actor, reviewer := s.memoryReviewer(r)
	edit := ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{c.Project, c.Layer, c.Slug},
		Content:          c.Content,
		BaseRev:          c.Base,
		SourceTaskID:     c.Task,
		SourceAttemptID:  c.Attempt,
		Section:          c.Section,
		Append:           c.Append,
		Remove:           c.Remove,
	}
	review := ProjectMemoryReview{Reason: c.Reason, Force: c.Force, Project: c.Project}
	var id string
	var err error
	action := r.PathValue("action")
	if action == "write" {
		autoBase := c.AutoBase
		if strings.TrimSpace(review.Reason) == "" {
			review.Reason = "direct write"
		}
		isLocalWorker := false
		if reviewer {
			master, _ := s.identity(r)
			isLocalWorker = master && c.Pane != "" && s.sup.workerByPane(c.Pane) != ""
		}
		if !reviewer || isLocalWorker {
			a, e := s.memoryWorker(r, c)
			if e != nil {
				memoryAPIError(w, e)
				return
			}
			edit.SourceTaskID, edit.SourceAttemptID = a.TaskID, a.AttemptID
			id, err = s.sup.WriteProjectMemory(ProjectMemoryActor{"worker", a.WorkerName}, edit, review, autoBase)
		} else {
			id, err = s.sup.WriteProjectMemory(actor, edit, review, autoBase)
		}
		if err == nil {
			writeJSON(w, 200, map[string]any{"ok": true, "rev_id": id})
			return
		}
	} else if action == "propose" {
		// Hub workers share the master's transport token. Only a bound local
		// worker pane distinguishes their CLI calls from the Hub router.
		if reviewer {
			master, _ := s.identity(r)
			if !master || c.Pane == "" || s.sup.workerByPane(c.Pane) == "" {
				memoryAPIError(w, errMemoryPropose)
				return
			}
		}
		a, e := s.memoryWorker(r, c)
		if e != nil {
			memoryAPIError(w, e)
			return
		}
		edit.SourceTaskID, edit.SourceAttemptID = a.TaskID, a.AttemptID
		if len(c.Evidence) == 0 {
			memoryAPIError(w, errors.New("evidence_refs required"))
			return
		}
		for _, ref := range c.Evidence {
			if strings.TrimSpace(ref) == "" {
				memoryAPIError(w, errors.New("empty evidence reference"))
				return
			}
		}
		id, err = s.sup.SubmitProposal(ProjectMemoryActor{"worker", a.WorkerName}, edit, c.Evidence)
		if err == nil {
			writeJSON(w, 201, map[string]string{"proposal_id": id})
			return
		}
	} else {
		if !reviewer {
			memoryAPIError(w, errMemoryReview)
			return
		}
		if strings.TrimSpace(c.Reason) == "" {
			memoryAPIError(w, errors.New("review reason required"))
			return
		}
		switch action {
		case "commit":
			id, err = s.sup.CommitProjectMemory(actor, edit, review)
		case "approve":
			if c.All {
				if c.Proposal != "" {
					memoryAPIError(w, errors.New("cannot combine --all with --proposal-id"))
					return
				}
				s.approveAllProposals(w, r, actor, c)
				return
			}
			id, err = s.sup.ApproveProposal(actor, c.Proposal, review)
		case "reject":
			err = s.sup.rejectProjectProposal(actor, c.Project, c.Proposal, c.Reason)
		case "restore":
			id, err = s.sup.restoreDream(actor, c.Project, c.Revision, c.Reason)
		case "revert":
			id, err = s.sup.RevertProjectMemory(actor, c.Revision, review)
		default:
			http.NotFound(w, r)
			return
		}
		if err == nil {
			writeJSON(w, 200, map[string]any{"ok": true, "rev_id": id})
			return
		}
	}
	memoryAPIError(w, err)
}

func (s *Server) approveAllProposals(w http.ResponseWriter, r *http.Request, actor ProjectMemoryActor, c memoryCommand) {
	rows, err := s.sup.readDB().QueryContext(r.Context(), `SELECT proposal_id,project_id FROM project_memory_proposals WHERE status='pending' AND (?1='' OR project_id=?1) ORDER BY rowid ASC`, c.Project)
	if err != nil {
		memoryAPIError(w, err)
		return
	}
	type item struct{ id, project string }
	var pending []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.project); err != nil {
			rows.Close()
			memoryAPIError(w, err)
			return
		}
		pending = append(pending, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		memoryAPIError(w, err)
		return
	}
	type approvedItem struct {
		ProposalID string `json:"proposal_id"`
		ProjectID  string `json:"project_id"`
		RevID      string `json:"rev_id"`
	}
	type skippedItem struct {
		ProposalID string `json:"proposal_id"`
		ProjectID  string `json:"project_id"`
		Error      string `json:"error"`
	}
	approved := []approvedItem{}
	conflicts := []skippedItem{}
	skipped := []skippedItem{}
	for _, it := range pending {
		revID, err := s.sup.ApproveProposal(actor, it.id, ProjectMemoryReview{Reason: c.Reason, Force: c.Force, Project: it.project})
		switch {
		case err == nil:
			approved = append(approved, approvedItem{ProposalID: it.id, ProjectID: it.project, RevID: revID})
		case errors.Is(err, ErrProjectMemoryConflict):
			conflicts = append(conflicts, skippedItem{ProposalID: it.id, ProjectID: it.project, Error: err.Error()})
		default:
			skipped = append(skipped, skippedItem{ProposalID: it.id, ProjectID: it.project, Error: err.Error()})
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"approved":       approved,
		"approved_count": len(approved),
		"conflicts":      conflicts,
		"conflict_count": len(conflicts),
		"skipped":        skipped,
		"skipped_count":  len(skipped),
	})
}

func (s *Server) memoryReadProject(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	project := q.Get("project_id")
	if project == "" {
		memoryAPIError(w, errors.New("project_id required"))
		return "", false
	}
	if _, ok := s.memoryReviewer(r); !ok {
		if _, err := s.memoryWorker(r, memoryCommand{Project: project, Attempt: q.Get("attempt_id")}); err != nil {
			memoryAPIError(w, err)
			return "", false
		}
	}
	return project, true
}

func (s *Server) memorySearch(w http.ResponseWriter, r *http.Request) {
	project, ok := s.memoryReadProject(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := 10
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			memoryAPIError(w, errors.New("invalid limit"))
			return
		}
		limit = n
	}
	var archive bool
	if q.Has("include_archive") {
		var err error
		archive, err = strconv.ParseBool(q.Get("include_archive"))
		if err != nil {
			memoryAPIError(w, err)
			return
		}
	}
	hits, err := s.sup.SearchProjectMemory(project, q.Get("query"), limit, archive)
	if err != nil {
		memoryAPIError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"matches": hits})
}

func (s *Server) memoryShow(w http.ResponseWriter, r *http.Request) {
	project, ok := s.memoryReadProject(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	docs, err := s.sup.ProjectMemoryDocs(project, q.Get("archive") == "1")
	if err != nil {
		memoryAPIError(w, err)
		return
	}
	if docs == nil {
		docs = []ProjectMemoryDoc{}
	}
	writeJSON(w, 200, map[string]any{"documents": docs})
}

type memoryProposal struct {
	Head     int64 `json:"current_rev"`
	Conflict bool  `json:"conflict"`
	Age      int64 `json:"age_seconds"`
	Legacy   bool  `json:"age_lower_bound,omitempty"`
	Overdue  bool  `json:"overdue"`
	memoryCommand
	Status   string `json:"status"`
	Author   string `json:"author"`
	Reviewer string `json:"reviewer"`
}

func (s *Server) memoryProposals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.memoryReviewer(r); !ok {
		memoryAPIError(w, errMemoryReview)
		return
	}
	q := r.URL.Query()
	rows, err := s.sup.readDB().QueryContext(r.Context(), `SELECT proposal_id,project_id,layer,slug,base_rev,proposed_content,evidence_refs,status,author,source_task_id,source_attempt_id,coalesce(reviewer,''),coalesce(reason,''),
 coalesce((SELECT rev FROM project_memory_docs d WHERE (d.project_id,d.layer,d.slug)=(p.project_id,p.layer,p.slug)),0),c.observed_at,c.legacy
 FROM project_memory_proposals p JOIN proposal_clock c USING(proposal_id) WHERE (?1='' OR project_id=?1) AND (?2='' OR status=?2) ORDER BY project_id,c.observed_at,p.rowid`, q.Get("project_id"), q.Get("status"))
	if err != nil {
		memoryAPIError(w, err)
		return
	}
	defer rows.Close()
	proposals := []memoryProposal{}
	for rows.Next() {
		var p memoryProposal
		var raw string
		err = rows.Scan(&p.Proposal, &p.Project, &p.Layer, &p.Slug, &p.Base, &p.Content, &raw, &p.Status, &p.Author, &p.Task, &p.Attempt, &p.Reviewer, &p.Reason, &p.Head, &p.Age, &p.Legacy)
		p.Age = max(0, time.Now().UnixMilli()-p.Age) / 1000
		p.Conflict = p.Status == "pending" && p.Head != p.Base
		p.Overdue = p.Status == "pending" && p.Age >= 7*86400
		if err == nil {
			err = json.Unmarshal([]byte(raw), &p.Evidence)
		}
		if err != nil {
			memoryAPIError(w, err)
			return
		}
		proposals = append(proposals, p)
	}
	if err = rows.Err(); err != nil {
		memoryAPIError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"proposals": proposals})
}
