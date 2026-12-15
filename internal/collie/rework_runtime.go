package collie

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type reworkDelivery struct {
	Mode      string `json:"mode"`
	AttemptID string `json:"attempt_id"`
}

// The review receipt fixes the revision, instruction and continuation identity.
// Retrying after a transport failure must not send a second instruction or
// launch a successor for a later submission of the same active attempt.
func (sp *Super) continueRework(receipt TaskReceipt) (reworkDelivery, error) {
	var reviewed struct {
		Revision int64 `json:"revision"`
		ReviewProgress
	}
	if err := json.Unmarshal(receipt.ResponseJSON, &reviewed); err != nil {
		return reworkDelivery{}, err
	}
	if reviewed.EscalationSuggested {
		return reworkDelivery{"escalate", receipt.AttemptID}, nil
	}
	key := "rework/" + receipt.ScopeKey
	id := spawnIdentity{TaskID: receipt.TaskID, PreviousAttemptID: receipt.AttemptID, RequestID: key}
	task, err := sp.ledger.GetTask(receipt.TaskID)
	if err != nil {
		return reworkDelivery{}, err
	}
	old, err := sp.ledger.GetAttempt(receipt.AttemptID)
	if err != nil {
		return reworkDelivery{}, err
	}
	if _, err := sp.ledger.GetReceipt(key); err == nil {
		return reworkDelivery{"send", old.AttemptID}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return reworkDelivery{}, err
	}
	sp.mu.Lock()
	w := sp.st.Workers[old.WorkerName]
	matches := w != nil && w.AttemptID == old.AttemptID && w.TaskID == task.TaskID && w.Machine == old.Machine && kinds[w.Kind] == old.Engine
	// If a start was registered but the worker binding was not saved, spawn
	// may finish the same reservation. A later revision cannot start it anew.
	started, err := sp.ledger.GetAttempt(id.attempt())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		sp.mu.Unlock()
		return reworkDelivery{}, err
	}
	reserved := err == nil
	if reserved {
		cur := sp.st.Workers[started.WorkerName]
		if task.LatestAttemptID != started.AttemptID || started.Status != "starting" || cur != nil && cur.AttemptID == started.AttemptID {
			defer sp.mu.Unlock()
			if cur != nil && cur.AttemptID == started.AttemptID && cur.Status == "failed" {
				return reworkDelivery{}, fmt.Errorf("rework launch failed: %s", cur.Note)
			}
			return reworkDelivery{started.ReworkMode, started.AttemptID}, nil
		}
	} else if task.Revision != reviewed.Revision || task.ReviewState != ReviewRework || task.LatestAttemptID != old.AttemptID {
		sp.mu.Unlock()
		return reworkDelivery{}, ErrTaskTransition
	}
	task.Revision = reviewed.Revision
	brief := fmt.Sprintf("Original submission revision %d. ", reviewed.Revision-1) + reworkBrief(task)
	if !reserved && matches && !w.Ended && !w.Stopped && (w.PaneID != "" || structuredDriver(w.Driver) && w.HandleID == old.HandleID && w.Epoch == old.Epoch) && (old.NativeSessionID == "" || w.Session == "" || old.NativeSessionID == w.Session) {
		defer sp.mu.Unlock()
		cmd := ledgerCommand{receiptKind: dispatchAccepted, eventKind: "rework_send", taskID: task.TaskID, attemptID: old.AttemptID}
		_, err = sp.ledger.apply(key, cmd, struct {
			Text   string        `json:"text"`
			Base   int64         `json:"base_revision"`
			Failed []ReportCheck `json:"failed_criteria"`
		}{brief, reviewed.Revision - 1, reviewed.FailedCriteria}, func(m *ledgerMutation) error {
			if m.task.Revision != reviewed.Revision {
				return ErrTaskTransition
			}
			m.task.ScheduleState, m.task.ReviewState = ScheduleRunning, ReviewPending
			_, e := m.tx.Exec("UPDATE task_attempts SET status='running',ended_at=0 WHERE attempt_id=?", old.AttemptID)
			return e
		})
		return reworkDelivery{"send", old.AttemptID}, err
	}
	session, cwd := old.NativeSessionID, old.Cwd
	if matches {
		session = firstNonEmpty(session, w.Session)
		cwd = firstNonEmpty(w.Cwd, cwd)
	}
	sp.mu.Unlock()
	mode := "resume"
	if session == "" {
		mode = "handoff"
		brief, err = sp.ledger.handoffBrief(task, old.AttemptID, brief)
		if err != nil {
			return reworkDelivery{}, err
		}
	}
	name := "rework-" + hashToken(key)[:16]
	_, launch, err := sp.spawn(old.Engine, cwd, brief, task.ThreadID, name, routerName, old.Machine, old.RequestedModel, old.Effort, nil, false, session, true, id)
	if err != nil {
		return reworkDelivery{}, err
	}
	select {
	case err = <-launch:
		if err != nil {
			return reworkDelivery{}, fmt.Errorf("%s failed: %w", mode, err)
		}
	case <-time.After(2 * time.Second):
		// The attempt is durable; node receipt reconciliation owns a slow launch.
		return reworkDelivery{mode, id.attempt()}, nil
	}
	a, err := sp.ledger.GetAttempt(id.attempt())
	if err != nil {
		return reworkDelivery{}, err
	}
	return reworkDelivery{a.ReworkMode, a.AttemptID}, nil
}

const handoffTailMaxRunes = 1900

func tailTruncate(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return "[truncated]\n" + string(runes[len(runes)-maxRunes:])
}

func extractToolOutputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var item struct {
		Status           string          `json:"status"`
		Error            json.RawMessage `json:"error"`
		Stderr           string          `json:"stderr"`
		AggregatedOutput string          `json:"aggregatedOutput"`
		Output           string          `json:"output"`
		RawOutput        json.RawMessage `json:"rawOutput"`
		Content          json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return strings.TrimSpace(string(raw))
	}
	var parts []string
	if s := strings.TrimSpace(item.Stderr); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(item.AggregatedOutput); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(item.Output); s != "" && s != strings.TrimSpace(item.AggregatedOutput) {
		parts = append(parts, s)
	}
	if len(item.RawOutput) > 0 {
		if s, ok := acpContentText(item.RawOutput); ok && strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		} else if trimmed := string(bytes.TrimSpace(item.RawOutput)); trimmed != "" && trimmed != "null" && trimmed != `""` {
			var str string
			if json.Unmarshal(item.RawOutput, &str) == nil && strings.TrimSpace(str) != "" {
				parts = append(parts, strings.TrimSpace(str))
			} else if len(parts) == 0 {
				parts = append(parts, trimmed)
			}
		}
	}
	if len(item.Content) > 0 && len(parts) == 0 {
		if s, ok := acpContentText(item.Content); ok && strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	if len(item.Error) > 0 {
		var errStr string
		if json.Unmarshal(item.Error, &errStr) == nil && strings.TrimSpace(errStr) != "" {
			parts = append(parts, strings.TrimSpace(errStr))
		} else if trimmed := string(bytes.TrimSpace(item.Error)); trimmed != "" && trimmed != "null" && trimmed != `""` {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return strings.TrimSpace(string(raw))
	}
	return strings.Join(parts, "\n")
}

func (l *TaskLedger) latestFailureOutputTail(attemptID string) string {
	if l == nil || l.db == nil || strings.TrimSpace(attemptID) == "" {
		return ""
	}
	rows, err := l.readDB().Query(`SELECT event FROM engine_events WHERE attempt_id=? ORDER BY cursor DESC, seq DESC LIMIT 40`, attemptID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var raw string
			if scanErr := rows.Scan(&raw); scanErr != nil {
				break
			}
			var env engineEnvelope
			if json.Unmarshal([]byte(raw), &env) != nil {
				continue
			}
			switch env.Kind {
			case "toolActivity":
				var ta ToolActivity
				if json.Unmarshal(env.Payload, &ta) != nil || len(ta.Item) == 0 {
					continue
				}
				var status struct {
					Status string          `json:"status"`
					Error  json.RawMessage `json:"error"`
				}
				_ = json.Unmarshal(ta.Item, &status)
				st := strings.ToLower(strings.TrimSpace(status.Status))
				hasErr := len(bytes.TrimSpace(status.Error)) > 0 && string(bytes.TrimSpace(status.Error)) != "null" && string(bytes.TrimSpace(status.Error)) != `""`
				if st == "failed" || st == "error" || hasErr || toolOutputIndicatesFailure(ta.Item) {
					if out := extractToolOutputText(ta.Item); out != "" {
						return tailTruncate(out, handoffTailMaxRunes)
					}
				}
			case "turnCompleted":
				var tc TurnCompleted
				if json.Unmarshal(env.Payload, &tc) != nil {
					continue
				}
				errText := strings.TrimSpace(string(bytes.TrimSpace(tc.Error)))
				if strings.EqualFold(tc.Status, "failed") || (errText != "" && errText != "null" && errText != `""`) {
					var parts []string
					if errText != "" && errText != "null" && errText != `""` {
						var s string
						if json.Unmarshal(tc.Error, &s) == nil && strings.TrimSpace(s) != "" {
							parts = append(parts, strings.TrimSpace(s))
						} else {
							parts = append(parts, errText)
						}
					}
					if strings.TrimSpace(tc.FinalText) != "" {
						parts = append(parts, strings.TrimSpace(tc.FinalText))
					}
					if len(parts) > 0 {
						return tailTruncate(strings.Join(parts, "\n"), handoffTailMaxRunes)
					}
				}
			case "fault":
				var flt Fault
				if json.Unmarshal(env.Payload, &flt) != nil {
					continue
				}
				msg := strings.TrimSpace(flt.Message)
				if flt.Code != "" && msg != "" {
					return tailTruncate(flt.Code+": "+msg, handoffTailMaxRunes)
				}
				if msg != "" {
					return tailTruncate(msg, handoffTailMaxRunes)
				}
			}
		}
	}
	var summary string
	if err := l.readDB().QueryRow(`SELECT coalesce(json_extract(payload_json,'$.summary'),'') FROM task_events
 WHERE attempt_id=? AND kind IN ('report_result','report_progress') AND audit_only=0 ORDER BY seq DESC LIMIT 1`, attemptID).Scan(&summary); err == nil && strings.TrimSpace(summary) != "" {
		return tailTruncate(summary, handoffTailMaxRunes)
	}
	return ""
}

func (l *TaskLedger) handoffBrief(task Task, originalAttempt, instruction string) (string, error) {
	task.LatestAttemptID = originalAttempt
	pointers, err := l.artifactPointers(task)
	if err != nil {
		return "", err
	}
	bounds := contractContext(DispatchContractV1{Scope: task.Scope, PermissionCeiling: task.PermissionCeiling}, "")
	var b strings.Builder
	b.WriteString("Structured handoff\nGoal: ")
	b.WriteString(task.Goal)
	b.WriteString(bounds)
	b.WriteString("\n")
	b.WriteString(pointers)
	if tail := l.latestFailureOutputTail(originalAttempt); tail != "" {
		b.WriteString("\nRecent failure output (tail):\n")
		b.WriteString(tail)
	}
	b.WriteString("\n")
	b.WriteString(instruction)
	return b.String(), nil
}
