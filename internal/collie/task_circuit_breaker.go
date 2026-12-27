package collie

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	taskCircuitBreakerThreshold = 3
	sameParamBreakerWindow      = 30 * time.Minute
)

// ErrCircuitBroken signals that consecutive startup/execution failures reached
// the hard circuit-breaker limit and blind retries are refused.
var ErrCircuitBroken = errors.New("task circuit broken")

func isAttemptFailureStatus(status string) bool {
	return status == "failed" || status == "interrupted"
}

// consecutiveTaskFailuresInTx counts trailing consecutive failed/interrupted
// attempts for taskID (ordered newest first by seq).
func consecutiveTaskFailuresInTx(tx *sql.Tx, taskID string) (int, error) {
	if tx == nil || strings.TrimSpace(taskID) == "" {
		return 0, nil
	}
	rows, err := tx.Query(`SELECT status FROM task_attempts WHERE task_id=? ORDER BY seq DESC LIMIT 16`, taskID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return 0, err
		}
		if !isAttemptFailureStatus(status) {
			break
		}
		n++
	}
	return n, rows.Err()
}

// consecutiveSameParamFailures counts trailing consecutive failed/interrupted
// attempts within sameParamBreakerWindow that share the exact same dispatch
// parameters (machine, engine, requested model, effort, goal, and cwd when not
// using an ephemeral worktree).
func consecutiveSameParamFailures(db *sql.DB, now time.Time, machine, engine, model, effort, cwd, goal string, worktree bool) (int, error) {
	if db == nil {
		return 0, nil
	}
	goal = uniqueBrief(goal)
	if goal == "" {
		return 0, nil
	}
	cutoff := now.Add(-sameParamBreakerWindow).UnixMilli()
	rows, err := db.Query(`SELECT a.status, a.cwd
 FROM task_attempts a
 JOIN tasks t ON t.task_id = a.task_id
 WHERE a.machine=? AND a.engine=? AND a.requested_model=? AND a.effort=? AND t.goal=? AND a.started_at>=?
 ORDER BY a.started_at DESC, a.rowid DESC
 LIMIT 16`, machine, engine, model, effort, goal, cutoff)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	wantCwd := canonicalWorkspacePath(cwd)
	n := 0
	for rows.Next() {
		var status, rowCwd string
		if err := rows.Scan(&status, &rowCwd); err != nil {
			return 0, err
		}
		if !worktree && wantCwd != "" && canonicalWorkspacePath(rowCwd) != wantCwd {
			continue
		}
		if !isAttemptFailureStatus(status) {
			break
		}
		n++
	}
	return n, rows.Err()
}

func circuitBrokenError(scope string, count int) error {
	return fmt.Errorf("%w: %s failed %d consecutive times (max %d); refusing blind retry — inspect errors via collie show/list, change engine/model/brief, or report to human",
		ErrCircuitBroken, scope, count, taskCircuitBreakerThreshold)
}
