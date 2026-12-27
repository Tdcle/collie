package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var receiptID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,79}$`)

// Local terminal IDs use a process ID (e.g. claude-12345). Other names like
// claude-review are ordinary workers and use the existing worker queue.
var externalPID = regexp.MustCompile(`^(codex|claude|agy)-[0-9]+$`)

type sidebarSend struct {
	IfBusy string `json:"if_busy,omitempty"`
	To     string `json:"to"`
	Text   string `json:"text"`
	Thread string `json:"thread,omitempty"`
}

type sendReceipt struct {
	Warning    string         `json:"warning,omitempty"`
	WatchState string         `json:"watch_state,omitempty"`
	Watch      *sidebarAnchor `json:"watch,omitempty"`
	ID         string         `json:"id"`
	To         string         `json:"to"`
	Hash       string         `json:"sha256"`
	Preview    string         `json:"preview"`
	Status     string         `json:"status"`
	Detail     string         `json:"detail,omitempty"`
}

// "unrouted" has never been forwarded. "legacy" is a durable one-shot claim:
// the old node has no way to distinguish a new request from a replay.
func (v sendReceipt) write(w http.ResponseWriter) {
	switch v.Status {
	case "legacy":
		v.Detail = firstNonEmpty(v.Detail, "older node: one send reserved; receiver receipt unavailable")
		v.Status = "unconfirmed"
	case "unrouted", "managed":
		v.Status = "unconfirmed"
	}
	writeJSON(w, 200, v)
}

func sidebarTarget(target string) bool {
	local, _ := split(target)
	return strings.Contains(local, ":") || externalTarget(target)
}

func externalTarget(target string) bool {
	local, _ := split(target)
	return externalPID.MatchString(local) || strings.HasPrefix(local, "cx-") ||
		strings.HasPrefix(local, "cl-") || strings.HasPrefix(local, "cd-") ||
		strings.HasPrefix(local, "ag-") || strings.HasPrefix(local, "gm-")
}

// Use the existing state file, with a FULL synchronous connection for the
// claim that must survive a crash before the non-transactional agent call.
func openSendReceipts(dir string) (*sql.DB, error) {
	db, err := openObservedSQLite(sqliteURI(filepath.Join(dir, "herd.db"), writerOptions+"&_pragma=synchronous(FULL)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS send_receipts (
		id TEXT PRIMARY KEY, target TEXT NOT NULL, digest TEXT NOT NULL, preview TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'unconfirmed', detail TEXT NOT NULL DEFAULT '')`)
	if err == nil {
		_, err = db.Exec(sidebarWatchSchema + engineOpSchema + replaySchema)
		if err == nil {
			err = migrateEngineOps(db)
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// GET only reads/reconciles. PUT binds the ID at the hub, and at the receiving
// machine only the INSERT winner may enter the underlying send operation.
func (s *Server) sidebarReceipt(w http.ResponseWriter, r *http.Request) {
	s.handleSidebarReceipt(w, r, false)
}

func (s *Server) handleSidebarReceipt(w http.ResponseWriter, r *http.Request, legacy bool) {
	id := r.PathValue("id")
	if !receiptID.MatchString(id) {
		writeJSON(w, 400, map[string]string{"error": "invalid send receipt ID"})
		return
	}
	if s.receipts == nil {
		writeJSON(w, 503, map[string]string{"error": "send receipt storage unavailable"})
		return
	}

	if s.node && r.Method == http.MethodGet && r.URL.Query().Has("observe") {
		s.observeReceipt(w, r, id)
		return
	}
	var body sidebarSend
	fresh := false
	var hash, managed string
	if r.Method == "PUT" {
		if !decode(w, r, &body) {
			return
		}
		body.To = strings.TrimSpace(body.To)

		local, machine := split(body.To)
		validTarget := sidebarTarget(body.To) || (!s.node && nameRe.MatchString(body.To))
		if !validTarget || strings.Contains(local, "@") || body.To != join(local, machine) || (s.node && machine != "") || strings.TrimSpace(body.Text) == "" {
			writeJSON(w, 400, map[string]string{"error": "expected a worker or session ID and nonempty text"})
			return
		}
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(body.Text)))
		status := "unconfirmed"
		if machine != "" {
			status = "unrouted"
		}
		// A managed pane has its own turn monitor. Resolve the alias before
		// the durable claim so a concurrent replay cannot also forward it.
		if s.sup != nil && strings.Contains(local, ":") {
			managed = s.sup.workerByPane(body.To)
			if managed != "" {
				status = "managed"
			}
		}
		if w, ok := s.engineWorker(body.To); ok {
			managed = w.Name
			status = "managed"
		}
		if body.IfBusy != "" {
			if !validBusyMode(body.IfBusy) || s.node || s.sup == nil || machine != "" || !nameRe.MatchString(body.To) || sidebarTarget(body.To) {
				writeJSON(w, 400, map[string]string{"error": "--if-busy requires warn, fail or queue and a native worker name"})
				return
			}
			managed, status = body.To, "managed"
		}
		won, err := s.claimSidebar(id, body, hash, status)
		if err != nil {
			fail(w, err)
			return
		}
		fresh = won
	}

	v := sendReceipt{ID: id}
	err := s.receipts.QueryRow(`SELECT target,digest,preview,status,detail FROM send_receipts WHERE id=?`, id).
		Scan(&v.To, &v.Hash, &v.Preview, &v.Status, &v.Detail)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "unconfirmed: no receipt recorded for " + id})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if v.Status == "accepted" {
		if r.Method == http.MethodGet && !s.node {
			err = s.receipts.QueryRow("SELECT state FROM sidebar_claims WHERE id=?", id).Scan(&v.WatchState)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				fail(w, err)
				return
			}
		}
		v.Watch, err = s.receiptAnchor(id)
		if err != nil {
			fail(w, err)
			return
		}
	}
	if r.Method == "PUT" && (body.To != v.To || hash != v.Hash) {
		writeJSON(w, 409, map[string]string{"error": "receipt ID already bound to different target or text"})
		return
	}
	local, machine := split(v.To)
	if fresh && v.Status == "managed" {
		v.Status = "queued"
		if body.IfBusy != "" {
			policy := followupPolicy{mode: body.IfBusy}
			v.Detail, err = s.sup.queueWorkerTarget(managed, body.Text, body.Thread, "", &policy)
			v.Warning = policy.warning
		} else {
			v.Detail, err = s.sup.queueWorkerAt(managed, body.Text, body.Thread, body.To)
		}
		if err != nil {
			v.Status, v.Detail = "rejected", err.Error()
		} else if v.Detail == "" {
			v.Status, v.Detail = "rejected", "managed worker exited before queueing"
		} else if err := s.sup.flush(); err != nil {
			v.Status, v.Detail = "managed", err.Error()
		}
		if _, err := s.finishSidebar(v, "managed"); err != nil {
			fail(w, err)
			return
		}
		v.respond(w, legacy)
		return
	}
	if (v.Status != "unconfirmed" && v.Status != "unrouted") || (machine == "" && !fresh) {
		v.respond(w, legacy)
		return
	}
	if fresh && s.sup != nil {
		s.sup.noteRouterStep("正在向会话 " + v.To + " 发送指令…")
	}

	before := v.Status
	if machine == "" {
		v.Status, v.Detail, v.Watch = s.submitSidebar(r.Context(), body)
	} else {
		if before == "unrouted" && r.Method != "PUT" {
			v.respond(w, legacy)
			return
		}
		m, err := s.fleet.machine(machine)
		if err != nil {
			v.Detail = err.Error()
			v.respond(w, legacy)
			return
		}
		if m.client == nil {
			v.Detail = "node API unavailable"
			v.respond(w, legacy)
			return
		}
		if before == "unrouted" {
			route := "unconfirmed" // only the receipt endpoint may ever see this ID
			if !m.sendReceipts {
				route = "legacy"
			}
			res, err := s.receipts.Exec(`UPDATE send_receipts SET status=? WHERE id=? AND status='unrouted'`, route, id)
			if err != nil {
				fail(w, err)
				return
			}
			n, _ := res.RowsAffected()
			if n == 0 { // another caller chose the route and owns the first attempt
				v.respond(w, legacy)
				return
			}
			before = route
		}
		body.To = local
		if before == "legacy" {
			v.Status, v.Detail = legacyNodeSend(r.Context(), m.client, body)
		} else {
			remote, err := remoteReceipt(r.Context(), m.client, r.Method, id, body)
			if err != nil {
				v.Detail = err.Error()
				v.respond(w, legacy)
				return
			}
			if remote.ID != id || remote.To != local || remote.Hash != v.Hash {
				v.Detail = "node receipt does not match this request"
				v.respond(w, legacy)
				return
			}
			v.Status, v.Detail, v.Watch = remote.Status, remote.Detail, remote.Watch
			if v.Status == "unconfirmed" {
				v.respond(w, legacy)
				return
			}
		}
	}

	won, err := s.finishSidebar(v, before)
	if err != nil {
		fail(w, err)
		return
	}
	if won && s.sup != nil && v.Status == "accepted" {
		if !strings.Contains(local, ":") {
			s.sup.noteExternalSent(v.To)
		}
		var thread string
		_ = s.receipts.QueryRow("SELECT thread FROM sidebar_claims WHERE id=?", id).Scan(&thread)
		s.sup.recordSidebarDispatch(v.To, v.Preview, thread)
	}
	v.respond(w, legacy)
}

// Finish the receiver's attempt even if the CLI or tunnel disconnects.
func (s *Server) submitSidebar(parent context.Context, body sidebarSend) (string, string, *sidebarAnchor) {
	// Preserve worker-first resolution for a local name that is also a sidebar ID.
	if s.sup != nil {
		if trigger, err := s.sup.queueWorker(body.To, body.Text, body.Thread); err != nil {
			return "rejected", err.Error(), nil
		} else if trigger != "" {
			if err := s.sup.flush(); err != nil {
				return "unconfirmed", err.Error(), nil
			}
			return "queued", trigger, nil
		}
	}
	if !sidebarTarget(body.To) {
		return "rejected", "no running worker or session named " + body.To, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer cancel()
	text := stripLeadingTriggerRef(body.Text)
	if text == "" {
		return "rejected", "empty prompt", nil
	}
	if strings.Contains(body.To, ":") {
		return "rejected", "pane sessions are no longer supported", nil
	}
	anchor := new(sidebarAnchor)
	code, detail := s.sendExternalText(ctx, body.To, text, "", "", anchor)
	switch {
	case code == 200:
		return "accepted", detail, anchor
	case code >= 400 && code < 500:
		return "rejected", detail, nil
	default:
		return "unconfirmed", detail, nil
	}
}

func nodeSendRequest(ctx context.Context, client *http.Client, method, path string, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return client.Do(req)
}

func legacyNodeSend(parent context.Context, client *http.Client, body sidebarSend) (string, string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer cancel()
	path := "/api/external/" + url.PathEscape(body.To) + "/send"
	if strings.Contains(body.To, ":") {
		path = "/api/agents/" + url.PathEscape(body.To) + "/prompt"
	}
	text := stripLeadingTriggerRef(body.Text)
	if text == "" {
		return "rejected", "empty prompt"
	}
	resp, err := nodeSendRequest(ctx, client, "POST", path, map[string]string{"text": text})
	if err != nil {
		return "legacy", err.Error()
	}
	defer resp.Body.Close()
	_, status, detail := legacySendResult(resp, body.To)
	if status == "accepted" {
		return status, detail
	}
	return "legacy", detail
}

// Pre-receipt APIs return a queued worker trigger, a successful submission,
// or an ambiguous backend result. A successful HTTP exchange alone is insufficient.
func legacySendResult(resp *http.Response, target string) (raw []byte, status, detail string) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "unconfirmed", err.Error()
	}
	var result struct {
		OK             bool
		Trigger, Error string
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, "unconfirmed", resp.Status
	}
	if resp.StatusCode == http.StatusAccepted && result.Trigger != "" {
		return raw, "queued", result.Trigger
	}
	if resp.StatusCode == http.StatusOK && result.OK {
		// A legacy Claude inbox could return 200 after a write without a transcript ack.
		local, _ := split(target)
		if strings.HasPrefix(local, "claude-") || strings.HasPrefix(local, "cl-") || strings.HasPrefix(local, "cd-") {
			return raw, "unconfirmed", "legacy Claude inbox write; session acceptance unconfirmed"
		}
		return raw, "accepted", ""
	}
	return raw, "unconfirmed", firstNonEmpty(result.Error, resp.Status)
}

func remoteReceipt(parent context.Context, client *http.Client, method, id string, body sidebarSend) (sendReceipt, error) {
	var v sendReceipt
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var payload any
	if method == "PUT" {
		payload = body
	}
	resp, err := nodeSendRequest(ctx, client, method, "/api/sidebar/sends/"+id, payload)
	if err != nil {
		return v, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var e struct{ Error string }
		if json.NewDecoder(resp.Body).Decode(&e) == nil && e.Error != "" {
			return v, errors.New(e.Error)
		}
		return v, fmt.Errorf("node returned %s (receipt support requires an updated node)", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return v, err
	}
	switch v.Status {
	case "accepted", "rejected", "unconfirmed":
		return v, nil
	}
	return v, errors.New("invalid node receipt")
}

// A storage failure disables tracked sends only. The legacy routes remain usable.
func (s *Server) initReceipts(dir string) {
	var err error
	if s.receipts, err = openSendReceipts(dir); err != nil {
		log.Printf("send receipts unavailable: %v", err)
	}
}
