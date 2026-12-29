package collie

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// A Machine is one computer Collie can drive: the hub's own machine, or a
// computer whose node has dialed in (see node.go).
type Machine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OS   string `json:"os,omitempty"`
	// Version of collie it runs; "" for nodes from before v0.2.5.
	Version string `json:"version,omitempty"`
	// Agents it has installed (codex, agy, claude); nil when not known.
	Agents []string  `json:"agents"`
	Home   string    `json:"home,omitempty"`
	Bin    string    `json:"-"`
	Local  bool      `json:"local"`
	Online bool      `json:"online"`
	Since  time.Time `json:"since,omitempty"`

	EngineCaps      []string `json:"engine_caps,omitempty"`
	attemptReceipts bool
	sendReceipts    bool         // advertised by the node for this tunnel
	client          *http.Client // remote only: the node's own API, through the tunnel
	ip              string       // remote only: where it connects from
	ui              string       // remote only: its local web UI (http://127.0.0.1:port), if any
	close           func()
}

// MachineError describes a machine-level fleet error (e.g. machine_offline).
type MachineError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *MachineError) Error() string { return e.Code + ": " + e.Message }

// Fleet tracks the hub's local machine and every connected remote node.
type Fleet struct {
	bins           map[string]string // Optional fixed local executables, set before use. Nil uses host discovery.
	mu             sync.RWMutex
	local          *Machine
	remote         map[string]*Machine
	winConnections tunnelHistory // protected by mu
	onChange       func()
}

func newFleet(hostname, home string) *Fleet {
	return &Fleet{
		local:  &Machine{ID: "", Name: hostname, Home: home, Local: true, Online: true},
		remote: map[string]*Machine{},
	}
}

// split turns "id@mac" into ("id", "mac").
func split(id string) (local, machine string) {
	if i := strings.LastIndexByte(id, '@'); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

func join(id, machine string) string {
	if machine == "" || id == "" {
		return id
	}
	return id + "@" + machine
}

func machineOf(id string) string { _, m := split(id); return m }

func cloneMachine(m *Machine) Machine {
	cp := *m
	cp.EngineCaps = append([]string(nil), m.EngineCaps...)
	if m.Agents != nil {
		cp.Agents = append([]string(nil), m.Agents...)
	}
	return cp
}

func (f *Fleet) machine(id string) (*Machine, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if id == "" {
		cp := cloneMachine(f.local)
		return &cp, nil
	}
	m := f.remote[id]
	if m == nil || !m.Online {
		return nil, &MachineError{Code: "machine_offline", Message: fmt.Sprintf("machine %q is not connected", id)}
	}
	cp := cloneMachine(m)
	return &cp, nil
}

// Machines lists the hub's machine first, then the others by name.
func (f *Fleet) Machines() []Machine {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := []Machine{cloneMachine(f.local)}
	out[0].Agents = f.localAgents(f.local.Home, false)
	var rs []Machine
	for _, m := range f.remote {
		rs = append(rs, cloneMachine(m))
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return append(out, rs...)
}

// Nodes advertise GOOS/GOARCH on the tunnel. Older machine records can
// contain a short OS label or only a home directory.
func (m *Machine) isWindows() bool {
	osName, _, _ := strings.Cut(strings.TrimSpace(m.OS), "/")
	if osName == "" {
		return isWindowsPath(m.Home)
	}
	return strings.EqualFold(osName, "win") || strings.EqualFold(osName, "windows")
}

func (f *Fleet) attach(m *Machine) {
	f.mu.Lock()
	if m.isWindows() {
		f.winConnections.record(time.Now(), f.remote[m.ID] != nil)
	}
	if old := f.remote[m.ID]; old != nil && old.close != nil {
		old.close()
	}
	f.remote[m.ID] = m
	cb := f.onChange
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (f *Fleet) RenameMachine(id, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	f.mu.Lock()
	if id == "" || id == "hub" {
		f.local.Name = name
	} else if m := f.remote[id]; m != nil {
		m.Name = name
	}
	cb := f.onChange
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (f *Fleet) detach(id string, m *Machine) bool {
	f.mu.Lock()
	detached := false
	if cur := f.remote[id]; cur == m || m == nil {
		if cur != nil {
			if cur.Online {
				detached = true
			}
			cur.Online = false
			if cur.close != nil && m == nil {
				cur.close()
			}
		}
		if m == nil {
			delete(f.remote, id)
		}
	}
	cb := f.onChange
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	return detached
}

func (f *Fleet) purgeMachine(id string) {
	if id == "" {
		return
	}
	f.mu.Lock()
	if cur := f.remote[id]; cur != nil {
		cur.Online = false
		if cur.close != nil {
			cur.close()
		}
		delete(f.remote, id)
	}
	cb := f.onChange
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// Client returns the HTTP client for a remote machine's node API.
func (f *Fleet) Client(machine string) (*http.Client, error) {
	m, err := f.machine(machine)
	if err != nil {
		return nil, err
	}
	if m.client == nil {
		return nil, fmt.Errorf("machine %q has no node API", machine)
	}
	return m.client, nil
}

// streamDialer opens a fresh multiplexed stream for one purpose on a node.
func streamDialer(open func() (net.Conn, error), kind string) func(ctx context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := open()
		if err != nil {
			return nil, err
		}
		dl := time.Now().Add(5 * time.Second)
		if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
			dl = ctxDL
		}
		_ = c.SetWriteDeadline(dl)
		stop := context.AfterFunc(ctx, func() {
			_ = c.SetWriteDeadline(time.Now())
		})
		_, err = c.Write([]byte(kind + "\n"))
		if !stop() {
			c.Close()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if err != nil {
			c.Close()
			return nil, err
		}
		_ = c.SetWriteDeadline(time.Time{})
		return c, nil
	}
}
