package collie

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const appDriver = "app-server"
const acpDriver = "acp"
const piDriver = "rpc"
const engineCapability = "codex:app-server:v1"
const enginePath = "/api/node/engine/"
const engineOpSchema = `CREATE TABLE IF NOT EXISTS engine_ops (
 op_id TEXT PRIMARY KEY, digest TEXT NOT NULL, status INTEGER NOT NULL DEFAULT 0,
 response BLOB NOT NULL DEFAULT '{}');`

func (s *Server) initEngines() {
	if s.receipts == nil {
		return
	}
	ledgerDir := ""
	if s.sup != nil && s.sup.dir != "" {
		ledgerDir = s.sup.dir
	} else if s.home != "" {
		ledgerDir = filepath.Join(s.home, ".collie")
	}
	if ledgerDir != "" {
		l := NewProcessLedger(filepath.Join(ledgerDir, "process_ledger.json"))
		_ = l.SweepOrphans()
		setDefaultProcessLedger(l)
	}
	m, err := NewEngineManager(16, 512, func() EngineDriver { return NewCodexAppServerDriver(findBin("codex", s.home)) })
	if err != nil {
		panic(err)
	}
	m.factories[acpDriver] = func() EngineDriver { return NewAgyAcpDriver(findBin("agy", s.home)) }
	m.factories[piDriver] = func() EngineDriver { return NewPiRpcDriver(findBin("pi", s.home)) }
	m.journal = s.receipts
	s.engines = m
	_ = expireReplay(s.receipts, time.Now())
}
func (s *Server) closeEngines() {
	if s.engines != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.engines.Close(ctx)
	}
}

func (w Worker) engineRef() SessionRef { return SessionRef{w.Name, w.HandleID, w.Epoch, w.Session} }

// supportsWorker reports whether the node can launch this kind of worker.
func (m *Machine) supportsWorker(kind string) bool {
	driver := engineDriverName(kind)
	return driver == "" || slices.Contains(m.EngineCaps, kind+":"+driver+":v1")
}
func engineDriverName(kind string) string {
	switch kind {
	case "codex":
		return appDriver
	case "agy":
		return acpDriver
	case "pi":
		return piDriver
	}
	return ""
}
func (s *Server) engineCapabilities() []string {
	caps := []string{treeCap, identityCap}
	if s.engines != nil {
		caps = append(caps, receiptCap, batchCap, replayCap)
		for _, kind := range []string{"codex", "agy", "pi"} {
			if findBin(kind, s.home) != "" {
				caps = append(caps, kind+":"+engineDriverName(kind)+":v1")
			}
		}
	}
	return caps
}

type engineHTTPError struct {
	status  int
	message string
}

func (e *engineHTTPError) Error() string { return e.message }
func engineFailure(err error) (int, json.RawMessage) {
	code := http.StatusBadRequest
	var he *engineHTTPError
	switch {
	case errors.As(err, &he):
		code = he.status
	case errors.Is(err, sql.ErrNoRows):
		code = 404
	case errors.Is(err, ErrWorkerEngineBusy), errors.Is(err, ErrEngineCapacity), errors.Is(err, ErrReceiptConflict):
		code = 409
	}
	data, _ := json.Marshal(map[string]string{"error": err.Error()})
	return code, data
}

func engineStorageFailure(err error) (int, json.RawMessage) {
	return engineFailure(&engineHTTPError{http.StatusServiceUnavailable, "engine receipt storage: " + err.Error()})
}

// A committed claim precedes every native side effect. A node crash between
// the claim and result leaves an ambiguous receipt which can never re-execute.
func (s *Server) engineOp(ctx context.Context, op string, q url.Values, body json.RawMessage) (int, json.RawMessage) {
	if s.engines == nil || s.receipts == nil {
		return engineFailure(&engineHTTPError{503, "engine host unavailable"})
	}
	if op == "ack" {
		var a replayAck
		if err := json.Unmarshal(body, &a); err != nil {
			return engineFailure(err)
		}
		if err := ackReplay(s.receipts, a.SessionRef, a.Cursor); err != nil {
			return engineStorageFailure(err)
		}
		return 200, json.RawMessage("{}")
	}
	read := op == "batch" || op == "snapshot" || op == "events"
	var claimed SessionRef
	if !read {
		id := q.Get("opID")
		if id == "" || len(id) > 256 || !json.Valid(body) {
			return engineFailure(errors.New("invalid opID or engine payload"))
		}
		var payload any
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			return engineFailure(err)
		}
		normalized, err := json.Marshal(payload)
		if err != nil {
			return engineFailure(err)
		}
		digest := hashToken(op + "\n" + string(normalized))
		if err = json.Unmarshal(body, &claimed); err != nil {
			return engineFailure(err)
		}
		if q.Get("receiptOnly") == "1" {
			return s.readEngineReceipt(ctx, id, op, digest, claimed)
		}
		now := time.Now().UnixMilli()
		r, err := s.receipts.Exec(`INSERT INTO engine_ops(op_id,digest,claimed_at,updated_at,boot_id,result_state,session_ref) VALUES(?,?,?,?,?,'claimed',?) ON CONFLICT DO NOTHING`, id, digest, now, now, s.engines.bootID, refJSON(claimed))
		if err != nil {
			return engineStorageFailure(err)
		}
		n, err := r.RowsAffected()
		if err != nil {
			return engineStorageFailure(err)
		}
		if n == 0 {
			return s.readEngineReceipt(ctx, id, op, digest, claimed)
		}
		// Tunnel lifetime is independent of the child and of this claimed write.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), engineBudget)
		defer cancel()
	}
	var value any
	var err error
	if op == "open" {
		var spec OpenSpec
		if err = json.Unmarshal(body, &spec); err == nil && spec.Identity != nil {
			kind := map[string]string{appDriver: "codex", acpDriver: "agy", piDriver: "pi"}[spec.Driver]
			var actualModel, actualEffort string
			actualModel, actualEffort, err = s.resolveDispatch(ctx, spec.Identity, spec.Cwd, kind, spec.Model, spec.Effort)
			if err == nil {
				spec.Model, spec.Effort = actualModel, actualEffort
			}
		}
		if err == nil {
			_, value, err = s.engines.open(ctx, spec, func(ref SessionRef) error {
				claimed = ref
				if e := s.updateEngineReceipt(q.Get("opID"), ref, 0, []byte("{}"), "claimed"); e != nil {
					return &engineHTTPError{503, e.Error()}
				}
				return nil
			})
			if err == nil {
				claimed = value.(SessionRef)
			}
		}
	} else {
		var ref SessionRef
		if read {
			ref.WorkerID = q.Get("worker")
			ref.HandleID = q.Get("handle")
			ref.Epoch, err = strconv.ParseUint(q.Get("epoch"), 10, 64)
		} else {
			err = json.Unmarshal(body, &ref)
		}
		var h *EngineHandle
		if err == nil {
			h = s.engines.findHandle(ref)
			if h == nil && !(op == "batch" && q.Get("replay") == "1") {
				err = sql.ErrNoRows
			}
		}
		if err == nil {
			switch op {
			case "batch":
				if q.Get("replay") == "1" {
					value, err = s.replayBatch(ctx, h, ref, q)
				} else {
					value, err = h.batch(ctx, q)
				}
			case "snapshot":
				value, err = h.Snapshot(ctx)
			case "events":
				var after uint64
				var limit int
				after, err = strconv.ParseUint(firstNonEmpty(q.Get("after"), "0"), 10, 64)
				if err == nil {
					limit, err = strconv.Atoi(firstNonEmpty(q.Get("limit"), "128"))
				}
				if err == nil {
					value = h.After(after, limit)
				}
			case "send":
				var spec SendSpec
				if err = json.Unmarshal(body, &spec); err == nil {
					value, err = h.Send(ctx, spec)
				}
			case "interrupt":
				var spec TurnRef
				if err = json.Unmarshal(body, &spec); err == nil {
					err = h.Interrupt(ctx, spec)
				}
			case "answer":
				var spec AnswerSpec
				if err = json.Unmarshal(body, &spec); err == nil {
					err = h.Answer(ctx, spec)
				}
			case "close":
				err = h.Close(ctx)
			default:
				err = errors.New("unknown engine operation")
			}
		}
	}
	code := 200
	raw := json.RawMessage("{}")
	if value != nil && err == nil {
		raw, err = json.Marshal(value)
	}
	if err != nil {
		code, raw = engineFailure(err)
	}
	if !read {
		state := "ok"
		if code != 200 {
			state = "failed"
		}
		if err = s.updateEngineReceipt(q.Get("opID"), claimed, code, raw, state); err != nil {
			return engineStorageFailure(err)
		}
	}
	return code, raw
}
func (s *Server) engineRoutes(mux *http.ServeMux) {
	for _, op := range []string{"ack", "open", "send", "interrupt", "answer", "snapshot", "events", "batch", "close"} {
		method := "POST"
		if op == "batch" || op == "events" || op == "snapshot" {
			method = "GET"
		}
		mux.HandleFunc(method+" "+enginePath+op, func(w http.ResponseWriter, r *http.Request) {
			var body []byte
			var err error
			if method == "POST" {
				body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
				if err != nil {
					runtimeHTTPError(w, err)
					return
				}
			}
			code, raw := s.engineOp(r.Context(), op, r.URL.Query(), body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			w.Write(raw)
		})
	}
}

func (s *Server) engineCall(ctx context.Context, w Worker, op, id string, in, out any, q url.Values) error {
	if q == nil {
		q = url.Values{}
	}
	var data []byte
	var err error
	method := "GET"
	if in != nil {
		method = "POST"
		q.Set("opID", id)
		data, err = json.Marshal(in)
		if err != nil {
			return err
		}
	} else {
		q.Set("worker", w.Name)
		q.Set("handle", w.HandleID)
		q.Set("epoch", strconv.FormatUint(w.Epoch, 10))
	}
	var status int
	var raw json.RawMessage
	if w.Machine == "" {
		status, raw = s.engineOp(ctx, op, q, data)
	} else {
		client, e := s.fleet.Client(w.Machine)
		if e != nil {
			return e
		}
		req, e := http.NewRequestWithContext(ctx, method, "http://node"+enginePath+op+"?"+q.Encode(), bytes.NewReader(data))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		status = resp.StatusCode
		var reader io.Reader = resp.Body
		if op == "batch" {
			reader = io.LimitReader(reader, batchBytes+1)
		}
		raw, e = io.ReadAll(reader)
		if op == "batch" && len(raw) > batchBytes {
			return errors.New("oversized engine batch")
		}
		if e != nil {
			return e
		}
	}
	if status != 200 {
		var msg struct{ Error string }
		json.Unmarshal(raw, &msg)
		return &engineHTTPError{status, fmt.Sprintf("engine %s: %s", op, firstNonEmpty(msg.Error, strings.TrimSpace(string(raw))))}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (s *Server) nodeSupports(machine, cap string) bool {
	if machine == "" {
		return true
	}
	m, err := s.fleet.machine(machine)
	return err == nil && slices.Contains(m.EngineCaps, cap)
}
