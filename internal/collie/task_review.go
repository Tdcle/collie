package collie

import (
	"encoding/json"
	"fmt"
	"strings"
)

// A review covers every contract criterion. Later rounds can omit entries
// already passed, but must explicitly assess each outstanding failure.
func (m *ledgerMutation) reviewCriteria(r TaskReview) error {
	assessed := make(map[string]ReportCheck, len(r.Checks))
	for _, check := range r.Checks {
		if _, duplicate := assessed[check.ID]; duplicate {
			return fmt.Errorf("%w: duplicate check %q", ErrTaskTransition, check.ID)
		}
		assessed[check.ID] = check
	}
	prior := make(map[string]ReportCheck, len(m.task.PassedCriteria))
	for _, check := range m.task.PassedCriteria {
		prior[check.ID] = check
	}
	var next ReviewProgress
	for _, criterion := range m.task.Acceptance {
		check, ok := assessed[criterion.ID]
		if !ok {
			check = prior[criterion.ID]
		}
		delete(assessed, criterion.ID)
		switch check.Outcome {
		case "passed":
			next.PassedCriteria = append(next.PassedCriteria, check)
		case "failed":
			if strings.TrimSpace(check.Evidence) == "" {
				return fmt.Errorf("%w: missing failure evidence for %q", ErrTaskTransition, criterion.ID)
			}
			next.FailedCriteria = append(next.FailedCriteria, check)
		default:
			return fmt.Errorf("%w: expected passed or failed for %q", ErrTaskTransition, criterion.ID)
		}
	}
	if len(assessed) != 0 || (len(next.FailedCriteria) > 0) != (r.Decision == ReviewRework) {
		return fmt.Errorf("%w: checks must match the contract and review decision", ErrTaskTransition)
	}
	if len(m.task.FailedCriteria) > 0 && !failuresShrank(m.task.FailedCriteria, next.FailedCriteria) {
		next.NoProgressReworkCount = m.task.NoProgressReworkCount + 1
	}
	if next.NoProgressReworkCount >= 2 {
		next.EscalationSuggested = true
		next.SuggestedActions = []string{"change_contract", "replace_implementer", "ask_human"}
	}
	progress, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if _, err = m.tx.Exec("UPDATE tasks SET review_progress=? WHERE task_id=?", string(progress), r.TaskID); err != nil {
		return err
	}
	m.task.ReviewProgress, m.review = next, &next
	return nil
}

func (t Task) requiresAuthorization() bool {
	if t.HighImpact {
		return true
	}
	for _, p := range t.PermissionCeiling {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "deploy", "production", "release", "publish", "delete", "destructive", "high-impact", "high_impact":
			return true
		}
	}
	return false
}

// Add provenance to the audit only, preserving legacy receipt hashes.
func (m *ledgerMutation) reviewAudit(r TaskReview) error {
	mode := "manual"
	if r.Implicit {
		mode = "implicit"
	} else if len(r.Checks) > 0 {
		mode = "evidence"
		for _, c := range r.Checks {
			if strings.TrimSpace(c.Evidence) == "" {
				mode = "criteria"
				break
			}
		}
	}
	raw, err := json.Marshal(struct {
		TaskReview
		*ReviewProgress
		Mode     string `json:"review_mode"`
		Reviewer string `json:"reviewer"`
		Base     int64  `json:"base_revision"`
		Revision int64  `json:"revision"`
	}{r, m.review, mode, firstNonEmpty(r.reviewer, "ledger"), m.task.Revision, m.task.Revision + 1})
	m.payload = raw
	return err
}

// Fixing some criteria while introducing a different failure does not make
// the outstanding set a strict subset of the previous round.
func failuresShrank(previous, current []ReportCheck) bool {
	if len(current) >= len(previous) {
		return false
	}
	ids := make(map[string]bool, len(previous))
	for _, c := range previous {
		ids[c.ID] = true
	}
	for _, c := range current {
		if !ids[c.ID] {
			return false
		}
	}
	return true
}

func reworkBrief(task Task) string {
	checks := make(map[string]string, len(task.Acceptance))
	for _, c := range task.Acceptance {
		checks[c.ID] = c.Check
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s, revision %d. Rework only the failed criteria:\n", task.TaskID, task.Revision)
	for _, c := range task.FailedCriteria {
		fmt.Fprintf(&b, "- %s: %s\n  Failure evidence: %s\n", c.ID, checks[c.ID], c.Evidence)
	}
	var passed []string
	for _, c := range task.PassedCriteria {
		passed = append(passed, c.ID)
	}
	if len(passed) > 0 {
		fmt.Fprintf(&b, "Preserve already passed criteria: %s.", strings.Join(passed, ", "))
	}
	return strings.TrimSpace(b.String())
}
