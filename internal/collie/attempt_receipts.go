package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

// The primary key reserves each irreversible operation before entering herdr.
// An unanswered reservation is observable, never permission to launch again.
const attemptReceiptSchema = `
CREATE TABLE IF NOT EXISTS node_attempt_ops (
 attempt_id TEXT NOT NULL, op TEXT NOT NULL, digest TEXT NOT NULL,
 command TEXT NOT NULL, reply TEXT NOT NULL, PRIMARY KEY(attempt_id,op)
);`

type attemptCommand struct {
	Identity                               *dispatchIdentity `json:"identity,omitempty"`
	TaskID, AttemptID, Engine, Name, Cwd   string
	Args                                   []string
	Pane, Workspace, Session, Resume, Text string
}
type attemptReply struct {
	TaskID, AttemptID, Phase, State, Pane, Workspace, Session string
	Failure                                                   *HerdrError `json:",omitempty"`
}

func (s *Server) attemptStore() *sql.DB {
	if s.receipts != nil {
		return s.receipts
	}
	if s.sup != nil {
		return s.sup.db
	}
	return nil
}

func (s *Server) nodeAttempt(w http.ResponseWriter, r *http.Request) {
	id, op := r.PathValue("id"), r.PathValue("op")
	if !receiptID.MatchString(id) || (op != "start" && op != "deliver") {
		http.Error(w, "invalid attempt operation", 400)
		return
	}
	var cmd *attemptCommand
	if r.Method == http.MethodPut {
		cmd = new(attemptCommand)
		if !decode(w, r, cmd) {
			return
		}
		if cmd.AttemptID != id || cmd.TaskID == "" || !nameRe.MatchString(cmd.Name) || cmd.Name == routerName || machineOf(cmd.Pane) != "" || machineOf(cmd.Workspace) != "" {
			http.Error(w, "invalid attempt identity", 400)
			return
		}
	}
	// Commit the receiver receipt even when the tunnel disappears mid-operation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	v, err := s.attemptOperation(ctx, "", id, op, cmd)
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) attemptOperation(ctx context.Context, machine, id, op string, cmd *attemptCommand) (attemptReply, error) {
	var v attemptReply
	db := s.attemptStore()
	if db == nil {
		return v, errors.New("attempt receipt store unavailable")
	}
	if cmd != nil {
		if cmd.Engine != "claude" {
			return v, fmt.Errorf("PTY worker operation unsupported for %q", cmd.Engine)
		}
		raw, err := json.Marshal(cmd)
		if err != nil {
			return v, err
		}
		v = attemptReply{TaskID: cmd.TaskID, AttemptID: id, Phase: op, State: "unconfirmed"}
		seed, _ := json.Marshal(v)
		hash := hashToken(string(raw))
		claim, err := db.Exec("INSERT INTO node_attempt_ops VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING", id, op, hash, string(raw), string(seed))
		if err != nil {
			return v, err
		}
		n, err := claim.RowsAffected()
		if err != nil {
			return v, err
		}
		if n == 1 {
			return s.executeAttempt(ctx, db, machine, id, op, cmd, v)
		}

		var bound string
		if err = db.QueryRow("SELECT digest FROM node_attempt_ops WHERE attempt_id=? AND op=?", id, op).Scan(&bound); err != nil {
			return v, err
		}
		if bound != hash {
			return v, ErrReceiptConflict
		}
	}
	var reply, command string
	if err := db.QueryRow("SELECT reply,command FROM node_attempt_ops WHERE attempt_id=? AND op=?", id, op).Scan(&reply, &command); err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(reply), &v); err != nil {
		return v, err
	}
	if op == "start" {
		var original attemptCommand
		if err := json.Unmarshal([]byte(command), &original); err != nil {
			return v, err
		}
		if original.Engine != "claude" {
			return v, ErrTaskTransition
		}
		if v.Pane == "" || v.State == "rejected" || (v.Session != "" && v.State != "unconfirmed") {
			return v, nil
		}
		if sid := s.attemptSession(ctx, v.Pane, &original); sid != "" {
			v.Session, v.State, v.Failure = sid, "confirmed", nil
			b, _ := json.Marshal(v)
			_, err := db.Exec("UPDATE node_attempt_ops SET reply=? WHERE attempt_id=? AND op=? AND reply=?", string(b), id, op, reply)
			if err != nil {
				return v, err
			}
		}
	}
	return v, nil
}

// Only the durable claim winner enters herdr. An ambiguous failure keeps its
// reservation, while a definite refusal before submission can be retried.
func (s *Server) executeAttempt(ctx context.Context, db *sql.DB, machine, id, op string, cmd *attemptCommand, v attemptReply) (attemptReply, error) {
	var err error
	switch op {
	case "start":
		if cmd.Identity != nil {
			var model, effort string
			for i, arg := range cmd.Args {
				if i+1 < len(cmd.Args) {
					switch arg {
					case "--model":
						model = cmd.Args[i+1]
					case "--effort":
						effort = cmd.Args[i+1]
					}
				}
			}
			if err = s.verifyDispatch(ctx, cmd.Identity, cmd.Cwd, cmd.Engine, model, effort); err != nil {
				break
			}
		}
		anchor := startAgentAnchor{paneID: cmd.Pane, wsID: cmd.Workspace, sessionID: cmd.Session}
		anchor.onCreated = func(pane, ws string) error {
			provisional := v
			provisional.Pane, provisional.Workspace = pane, ws
			raw, _ := json.Marshal(provisional)
			_, err := db.Exec("UPDATE node_attempt_ops SET reply=? WHERE attempt_id=? AND op=?", string(raw), id, op)
			return err
		}
		v.Pane, v.Workspace, err = s.startAgentWithAnchor(ctx, machine, cmd.Engine, cmd.Name, cmd.Cwd, cmd.Name, cmd.Args, &anchor)
	case "deliver":
		// Only the pane recorded by this attempt can receive its first brief.
		var start attemptReply
		start, err = s.attemptOperation(ctx, machine, id, "start", nil)
		if err == nil && (start.TaskID != cmd.TaskID || start.State != "confirmed" || start.Pane != cmd.Pane || start.Session != "" && cmd.Session != "" && start.Session != cmd.Session) {
			err = ErrTaskTransition
		}
		if err == nil && start.Session != "" {
			current := s.attemptSession(ctx, start.Pane, cmd)
			if current == "" {
				_, e := db.Exec("DELETE FROM node_attempt_ops WHERE attempt_id=? AND op=?", id, op)
				if e != nil {
					return v, e
				}
				v.Failure = &HerdrError{Code: "agent_not_ready", Message: "waiting for original native session"}
				return v, nil
			}
			if current != start.Session {
				err = ErrTaskTransition
			}
		}
		if err == nil {
			v.Pane, v.Workspace, v.Session = start.Pane, start.Workspace, start.Session
			err = s.herdr.prompt(ctx, v.Pane, cmd.Text, false)
		}
	}
	var he *HerdrError
	switch {
	case err == nil:
		v.State = "confirmed"
	case errors.As(err, &he):
		v.Failure = he
		if op == "start" && he.Code == "agent_not_ready" && v.Pane != "" {
			v.State = "confirmed"
		} else if op == "deliver" && (he.Code == "agent_blocked" || he.Code == "agent_not_ready" || he.Code == "agent_not_found") {
			// These explicit rejections occurred before submission.
			_, e := db.Exec("DELETE FROM node_attempt_ops WHERE attempt_id=? AND op=?", id, op)
			return v, e
		} else if he.Code != "agent_start_transport_failed" && he.Code != "machine_offline" && he.Code != "agent_launch_pending" {
			v.State = "rejected"
		}
	case errors.Is(err, ErrTaskTransition):
		v.State = "rejected"
		v.Failure = &HerdrError{Code: "attempt_mismatch", Message: err.Error()}
	}
	if v.State == "rejected" && op == "start" && cmd.Pane != "" {
		v.Pane, v.Workspace, v.Session = cmd.Pane, cmd.Workspace, cmd.Session
	}
	if v.State == "confirmed" && v.Pane != "" {
		observed := s.attemptSession(ctx, v.Pane, cmd)
		if observed != "" {
			v.Session = observed
		} else if op == "start" {
			v.Session = cmd.Resume
			if v.Pane == cmd.Pane {
				v.Session = firstNonEmpty(v.Session, cmd.Session)
			}
		}
	}
	reply, _ := json.Marshal(v)
	_, err = db.Exec("UPDATE node_attempt_ops SET reply=? WHERE attempt_id=? AND op=?", string(reply), id, op)
	return v, err
}

func (s *Server) attemptSession(ctx context.Context, pane string, cmd *attemptCommand) string {
	var info struct{ Agent Agent }
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) != nil {
		return ""
	}
	a := info.Agent
	if deref(a.Name) != cmd.Name || deref(a.Agent) != cmd.Engine || a.Session == nil {
		return ""
	}
	return sessionID(a.Session.Kind, a.Session.Value)
}

func (sp *Super) workerOperation(ctx context.Context, w Worker, op string, cmd *attemptCommand) (reply attemptReply, opErr error) {
	defer func() {
		if errors.Is(opErr, ErrReceiptConflict) {
			if err := recordLedgerIncident(sp.db, "receipt_conflict", w.TaskID, w.AttemptID, "node/"+w.AttemptID+"/"+op); err != nil {
				log.Printf("record node receipt conflict: %v", err)
			}
		}
	}()
	if !w.NodeReceipts {
		return sp.s.attemptOperation(ctx, w.Machine, w.AttemptID, op, cmd)
	}
	var v attemptReply
	client, err := sp.s.herdr.Client(w.Machine)
	if err != nil {
		return v, err
	}
	method := http.MethodGet
	var body any
	if cmd != nil {
		local := *cmd
		local.Pane, _ = split(cmd.Pane)
		local.Workspace, _ = split(cmd.Workspace)
		body = local
		method = http.MethodPut
	}
	resp, err := nodeSendRequest(ctx, client, method, "/api/node/attempts/"+w.AttemptID+"/"+op, body)
	if err != nil {
		return v, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return v, sql.ErrNoRows
	}
	if resp.StatusCode == http.StatusConflict {
		var body struct{ Error string }
		if json.NewDecoder(resp.Body).Decode(&body) == nil && body.Error == ErrReceiptConflict.Error() {
			return v, ErrReceiptConflict
		}
	}
	if resp.StatusCode != 200 {
		return v, fmt.Errorf("attempt receipt: %s", resp.Status)
	}
	if err = json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return v, err
	}
	if v.AttemptID != w.AttemptID || v.TaskID != w.TaskID || v.Phase != op || machineOf(v.Pane) != "" || machineOf(v.Workspace) != "" {
		return v, ErrReceiptConflict
	}
	v.Pane = join(v.Pane, w.Machine)
	v.Workspace = join(v.Workspace, w.Machine)
	return v, nil
}
