package collie

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// herdrConn is a minimal client for one herdr socket API: newline-delimited
// JSON requests of the form {"id","method","params"} answered by
// {"id","result"} or {"id","error":{"code","message"}}. dial reaches the socket
// either directly (this machine) or through a node tunnel (another machine).
type herdrConn struct {
	dial func(ctx context.Context) (net.Conn, error)
	seq  atomic.Uint64
}

func unixDialer(socket string) func(ctx context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		c, err := dialHerdr(ctx, socket)
		if err != nil {
			return nil, fmt.Errorf("herdr socket unavailable (is `herdr server` running?): %w", err)
		}
		return c, nil
	}
}

// Record one outage per socket. A successful dial (including a later poll)
// closes it. Never log the path, arguments or child output.
var herdrOutages sync.Map           // socket digest -> first failure timestamp
func socketID(socket string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(socket)))[:12] }
func socketErrno(err error) int {
	var n syscall.Errno
	if errors.As(err, &n) {
		return int(n)
	}
	return 0
}

func recoveredHerdr(id string) {
	if start, ok := herdrOutages.LoadAndDelete(id); ok {
		log.Printf("herdr socket=%s recovered_ms=%d", id, time.Since(start.(time.Time)).Milliseconds())
	}
}

func dialHerdr(ctx context.Context, socket string) (net.Conn, error) {
	if socket == "" {
		return nil, fmt.Errorf("herdr socket not configured")
	}
	id := socketID(socket)
	c, err := dialHerdrRaw(ctx, socket)
	if err == nil {
		recoveredHerdr(id)
		return c, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	if _, loaded := herdrOutages.LoadOrStore(id, time.Now()); loaded {
		return nil, err
	}
	log.Printf("herdr socket=%s first_errno=%d", id, socketErrno(err))
	if !errors.Is(err, os.ErrNotExist) || !herdrLaunchAllowed(ctx, socket) {
		return nil, err
	}
	// Confirm absence twice. A transient restart or path error is not a launch signal.
	select {
	case <-ctx.Done():
		return nil, err
	case <-time.After(250 * time.Millisecond):
	}
	c, again := dialHerdrRaw(ctx, socket)
	if again == nil {
		recoveredHerdr(id)
		return c, nil
	}
	if !errors.Is(again, os.ErrNotExist) || ctx.Err() != nil || !startHerdrServer(id) {
		return nil, err
	}
	for range 40 {
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(250 * time.Millisecond):
		}
		if c, e := dialHerdrRaw(ctx, socket); e == nil {
			recoveredHerdr(id)
			return c, nil
		}
	}
	return nil, err
}

func herdrLaunchAllowed(parent context.Context, socket string) bool {
	home, _ := os.UserHomeDir()
	if socket != defaultHerdrSocket(home) {
		return false
	}
	if _, e := os.Lstat(socket); !os.IsNotExist(e) {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	// A service manager owns recovery, even if its unit is stopped or activating.
	if _, e := os.Stat("/run/systemd/system"); e == nil {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		for _, scope := range []string{"--system", "--user"} {
			if scope == "--user" && os.Getenv("XDG_RUNTIME_DIR") == "" {
				continue
			}
			out, err := exec.CommandContext(ctx, "systemctl", scope, "show", "-p", "LoadState", "--value", "herdr.service").Output()
			if err != nil || strings.TrimSpace(string(out)) != "not-found" {
				return false
			}
		}
	}
	for _, base := range []string{home + "/.config/systemd/user", "/etc/systemd/user", "/usr/lib/systemd/user"} {
		if _, err := os.Stat(filepath.Join(base, "herdr.service")); !os.IsNotExist(err) {
			return false
		}
	}
	// A running unmanaged server with a missing socket is ambiguous too.
	files, err := filepath.Glob("/proc/[0-9]*/comm")
	if err != nil || len(files) == 0 {
		return false
	}
	for _, p := range files {
		if data, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(data)) == "herdr" {
			return false
		}
	}
	return true
}

var herdrStarted atomic.Int64

func startHerdrServer(id string) bool {
	now := time.Now().Unix()
	last := herdrStarted.Load()
	if now-last < 30 || !herdrStarted.CompareAndSwap(last, now) {
		return false
	}
	home, _ := os.UserHomeDir()
	bin := findBin("herdr", home)
	if bin == "" {
		return false
	}
	cmd := exec.Command(bin, "server")
	cmd.Dir = home
	applySystemProxyEnv(cmd)
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("herdr socket=%s start_errno=%d", id, socketErrno(err))
		return false
	}
	log.Printf("herdr socket=%s child_pid=%d", id, cmd.Process.Pid)
	go func() { _ = cmd.Wait(); log.Printf("herdr socket=%s child_exit=%d", id, cmd.ProcessState.ExitCode()) }()
	return true
}

type herdrUnsent struct{ error }

func (e *herdrUnsent) Unwrap() error { return e.error }

type HerdrError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *HerdrError) Error() string { return e.Code + ": " + e.Message }

// call sends one request on a fresh connection and returns the raw result.
func (h *herdrConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if h == nil || h.dial == nil {
		return nil, fmt.Errorf("herdr socket not configured")
	}
	if params == nil {
		params = map[string]any{}
	}
	conn, err := h.dial(ctx)
	if err != nil {
		return nil, &herdrUnsent{err}
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	} else {
		conn.SetDeadline(time.Now().Add(30 * time.Second))
	}

	id := "co-" + strconv.FormatUint(h.seq.Add(1), 10)
	req, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return nil, err
	}

	r := bufio.NewReaderSize(conn, 256*1024)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("herdr %s: %w", method, err)
		}
		var env struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *HerdrError     `json:"error"`
		}
		if json.Unmarshal(line, &env) != nil || env.ID != id {
			continue
		}
		if env.Error != nil {
			return nil, env.Error
		}
		return env.Result, nil
	}
}

// ---- typed views over the parts of the API Collie uses ----

type Workspace struct {
	ID          string `json:"workspace_id"`
	Label       string `json:"label"`
	Number      int    `json:"number"`
	AgentStatus string `json:"agent_status"`
	PaneCount   int    `json:"pane_count"`
	Focused     bool   `json:"focused"`
}

type Pane struct {
	ID            string  `json:"pane_id"`
	WorkspaceID   string  `json:"workspace_id"`
	TabID         string  `json:"tab_id"`
	Agent         *string `json:"agent"`
	DisplayAgent  *string `json:"display_agent"`
	AgentStatus   string  `json:"agent_status"`
	Cwd           *string `json:"cwd"`
	ForegroundCwd *string `json:"foreground_cwd"`
	Title         *string `json:"terminal_title_stripped"`
	Revision      uint64  `json:"revision"`
	Focused       bool    `json:"focused"`
}

type Agent struct {
	Name          *string `json:"name"`
	PaneID        string  `json:"pane_id"`
	WorkspaceID   string  `json:"workspace_id"`
	Agent         *string `json:"agent"`
	DisplayAgent  *string `json:"display_agent"`
	AgentStatus   string  `json:"agent_status"`
	Cwd           *string `json:"cwd"`
	Ready         bool    `json:"interactive_ready"`
	LaunchPending bool    `json:"launch_pending"`
	StateSeq      uint64  `json:"state_change_seq"`
	TerminalTitle string  `json:"terminal_title_stripped"`
	Session       *struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"agent_session"`
}

type ReadResult struct {
	Text      string `json:"text"`
	Revision  uint64 `json:"revision"`
	Truncated bool   `json:"truncated"`
}

type Rect struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (h *Herdr) Workspaces(ctx context.Context) ([]Workspace, error) {
	var r struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	err := h.Call(ctx, "workspace.list", nil, &r)
	return r.Workspaces, err
}

func (h *Herdr) Panes(ctx context.Context) ([]Pane, error) {
	var r struct {
		Panes []Pane `json:"panes"`
	}
	err := h.Call(ctx, "pane.list", nil, &r)
	return r.Panes, err
}

func (h *Herdr) Agents(ctx context.Context) ([]Agent, error) {
	var r struct {
		Agents []Agent `json:"agents"`
	}
	err := h.Call(ctx, "agent.list", nil, &r)
	return r.Agents, err
}

func (h *Herdr) Read(ctx context.Context, paneID, source, format string, lines int) (ReadResult, error) {
	p := map[string]any{"pane_id": paneID, "source": source, "format": format, "strip_ansi": format != "ansi"}
	if lines > 0 {
		p["lines"] = lines
	}
	var r struct {
		Read ReadResult `json:"read"`
	}
	err := h.Call(ctx, "pane.read", p, &r)
	return r.Read, err
}

func (h *Herdr) PaneSize(ctx context.Context, paneID string) (Rect, error) {
	var r struct {
		Layout struct {
			Panes []struct {
				ID   string `json:"pane_id"`
				Rect Rect   `json:"rect"`
			} `json:"panes"`
		} `json:"layout"`
	}
	if err := h.Call(ctx, "pane.layout", map[string]any{"pane_id": paneID}, &r); err != nil {
		return Rect{}, err
	}
	for _, p := range r.Layout.Panes {
		if p.ID == paneID {
			return p.Rect, nil
		}
	}
	return Rect{Width: 120, Height: 40}, nil
}

// CreateWorkspace opens a new workspace (one shell pane) without stealing the
// TUI user's focus and returns its root pane id.
func (h *Herdr) CreateWorkspace(ctx context.Context, machine, cwd, label string) (workspaceID, paneID string, err error) {
	var r struct {
		Workspace struct {
			ID string `json:"workspace_id"`
		} `json:"workspace"`
		RootPane struct {
			ID string `json:"pane_id"`
		} `json:"root_pane"`
	}
	p := map[string]any{"label": label, "focus": false, "_machine": machine}
	if cwd != "" {
		p["cwd"] = cwd
	}
	err = h.Call(ctx, "workspace.create", p, &r)
	return r.Workspace.ID, r.RootPane.ID, err
}
