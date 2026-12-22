package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const reviewCap = "review:v2"

func requireReviewCap() error {
	raw, err := cliCall("GET", "/api/super/list?capabilities=1", nil)
	if err != nil {
		return err
	}
	var caps []string
	if json.Unmarshal(raw, &caps) != nil || !contains(caps, reviewCap) {
		return errors.New("Hub upgrade required for revision-bound review")
	}
	return nil
}

type pendingReview struct {
	Task       string                `json:"task_id"`
	Attempt    string                `json:"attempt_id"`
	Project    string                `json:"project_id"`
	Revision   int64                 `json:"revision"`
	Age        int64                 `json:"age_seconds"`
	Criteria   []AcceptanceCriterion `json:"criteria"`
	Artifacts  []ReportArtifact      `json:"artifacts"`
	Reviewer   string                `json:"reviewer"`
	HighImpact bool                  `json:"high_impact"`
	Next       string                `json:"next"`
	Summary    string                `json:"summary"`
	ReviewProgress
}

func (s *Server) ledgerPending(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UnixMilli()
	tx, err := s.sup.readDB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(r.Context(), `SELECT t.task_id,t.latest_attempt_id,coalesce(e.created_at,t.updated_at),coalesce(e.payload_json,'{}'),
 coalesce((SELECT a.worker_name FROM tasks v JOIN task_attempts a ON a.attempt_id=v.latest_attempt_id WHERE v.review_of_task_id=t.task_id ORDER BY v.updated_at DESC,v.task_id LIMIT 1),'')
 FROM tasks t LEFT JOIN task_events e ON e.rowid=(SELECT x.rowid FROM task_events x WHERE x.attempt_id=t.latest_attempt_id AND x.kind='report_result' AND x.audit_only=0 ORDER BY x.seq DESC LIMIT 1)
 WHERE t.review_state='submitted' AND (?1='' OR t.project_id=?1) ORDER BY e.created_at,t.task_id`, r.URL.Query().Get("project_id"))
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	defer rows.Close()
	list := []pendingReview{}
	for rows.Next() {
		var p pendingReview
		var at int64
		var raw []byte
		var report ReportPayloadV1
		if err = rows.Scan(&p.Task, &p.Attempt, &at, &raw, &p.Reviewer); err == nil {
			err = json.Unmarshal(raw, &report)
		}
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		task, err := readTask(tx, p.Task)
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		p.Project, p.Revision, p.Criteria, p.ReviewProgress = task.ProjectID, task.Revision, task.Acceptance, task.ReviewProgress
		p.Age = max(0, now-at) / 1000
		p.Artifacts, p.Summary = report.Artifacts, clip(report.Summary, 240)
		p.HighImpact = task.requiresAuthorization()
		p.Reviewer = firstNonEmpty(p.Reviewer, "未指派")
		p.Next = "核对产物后执行 ledger accept 或 ledger rework"
		if p.HighImpact {
			p.Next = "授权复核人核对后附 --revision、--authorize-review 和 --note"
		}
		list = append(list, p)
	}
	if err = rows.Err(); err != nil {
		runtimeHTTPError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		runtimeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"pending": list})
}
