package collie

func (l *TaskLedger) OpenTaskRequest(key string, r RequestSpec) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: reportAccepted, eventKind: "request_opened", taskID: r.TaskID, attemptID: r.AttemptID, requestID: r.RequestID}
	return l.apply(key, c, r, func(m *ledgerMutation) error {
		if !m.currentAttempt(r.AttemptID) || r.RequestID == "" || r.Prompt == "" || (r.Kind != "question" && r.Kind != "approval" && r.Kind != "blocked") {
			return ErrTaskTransition
		}
		err := m.insertRequest(r)
		if err != nil {
			return err
		}
		return m.refreshSchedule()
	})
}

type RequestDecision struct {
	DeliverAnswer bool   `json:"deliver_answer,omitempty"`
	RequestID     string `json:"request_id"`
	TaskID        string `json:"task_id"`
	AttemptID     string `json:"attempt_id"`
	Version       int64  `json:"version"`
	Resolution    string `json:"resolution"`
	ResolvedBy    string `json:"resolved_by"`
}

func (l *TaskLedger) ResolveTaskRequest(key string, d RequestDecision) (TaskReceipt, error) {
	return l.closeRequest(key, d, "resolved")
}
func (l *TaskLedger) CancelTaskRequest(key string, d RequestDecision) (TaskReceipt, error) {
	return l.closeRequest(key, d, "cancelled")
}

func (l *TaskLedger) closeRequest(key string, d RequestDecision, status string) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: reviewAccepted, eventKind: "request_" + status, taskID: d.TaskID, attemptID: d.AttemptID, requestID: d.RequestID}
	return l.apply(key, c, d, func(m *ledgerMutation) error {
		result, err := m.tx.Exec(`UPDATE task_requests SET status=?,version=version+1,resolved_by=?,resolution=?,resolved_at=?
 WHERE request_id=? AND task_id=? AND attempt_id=? AND version=? AND status='open'`,
			status, d.ResolvedBy, d.Resolution, m.now, d.RequestID, d.TaskID, d.AttemptID, d.Version)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrRequestVersion
		}
		if _, err = m.tx.Exec(`UPDATE task_outbox SET status='cancelled' WHERE request_id=? AND status='pending'`, d.RequestID); err != nil {
			return err
		}
		// A text answer may itself require durable delivery to the originating worker.
		m.notify = status == "resolved" && d.DeliverAnswer
		return m.refreshSchedule()
	})
}

func (m *ledgerMutation) insertRequest(r RequestSpec) error {
	_, err := m.tx.Exec(`INSERT INTO task_requests(request_id,task_id,attempt_id,kind,blocking,prompt,native_request_id,dialog_fingerprint,status,version,created_at)
 VALUES(?,?,?,?,?,?,?,?,'open',1,?)`, r.RequestID, r.TaskID, r.AttemptID, r.Kind, r.Blocking, r.Prompt, r.NativeRequestID, r.DialogFingerprint, m.now)
	return err
}
