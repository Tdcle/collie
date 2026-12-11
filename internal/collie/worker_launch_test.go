package collie

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestWorkerLaunchWorkspace(t *testing.T) {
	const conflict = "candidates: pane_id=old:p1 workspace_id=old status=idle"
	for _, tc := range []struct {
		name, code, message     string
		oldSession, liveSession string
		extraPane               bool
		httpCode                int
		status, ws, session     string
		closeNew                bool
	}{
		{name: "explicit rejection", code: "invalid_agent_argument", httpCode: 502, status: "failed", closeNew: true},
		{name: "original session rebound", code: "agent_name_taken", message: conflict, oldSession: "s1", liveSession: "s1", httpCode: 202, status: "waiting", ws: "old", session: "s1", closeNew: true},
		{name: "different live session", code: "agent_name_taken", message: conflict, oldSession: "s1", liveSession: "s2", httpCode: 409, status: "failed", ws: "old", session: "s1", closeNew: true},
		{name: "unrelated live pane", code: "agent_name_taken", message: conflict, liveSession: "s2", httpCode: 409, status: "failed", closeNew: true},
		{name: "agent waiting on dialog", code: "agent_not_ready", httpCode: 202, status: "blocked", ws: "new"},
		{name: "timeout", code: "agent_start_timeout", httpCode: 502, status: "failed", ws: "new"},
		{name: "routing timeout inside failure", code: "agent_start_failed", message: "workspace routing discovery timed out", httpCode: 502, status: "failed", ws: "new"},
		{name: "live split", code: "invalid_agent_argument", extraPane: true, httpCode: 502, status: "failed", ws: "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, sp, hub := newMockHerdrEnv(t, []mockHerdrPane{{paneID: "new:p1", wsID: "new", kind: "claude"}})
			node := &mockHerdrEnv{startErr: map[string]*HerdrError{"wk": {Code: tc.code, Message: tc.message}}}
			if tc.liveSession != "" {
				node.panes = append(node.panes, mockHerdrPane{name: "wk", paneID: "old:p1", wsID: "old", kind: "claude", status: "idle", session: tc.liveSession})
			}
			if tc.extraPane {
				node.panes = append(node.panes, mockHerdrPane{paneID: "new:p2", wsID: "new", kind: "claude", status: "working"})
			}
			s.herdr.attach(&Machine{ID: "node", Online: true, Agents: []string{"claude"}, conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				client, server := net.Pipe()
				go node.serveConn(server)
				return client, nil
			}}})
			if tc.oldSession != "" {
				sp.st.Workers["wk"] = &Worker{Name: "wk", Kind: "claude", Machine: "node", Ended: true, PaneID: "old:p1@node", WorkspaceID: "old@node", Session: tc.oldSession}
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/super/spawn", strings.NewReader(`{"name":"wk","kind":"claude","machine":"node","task":"work","by":"human"}`))
			s.superSpawn(rec, req)
			if rec.Code != tc.httpCode {
				t.Fatalf("HTTP %d, want %d: %s", rec.Code, tc.httpCode, rec.Body.String())
			}
			if rec.Code >= 400 {
				var res struct {
					Code       string
					Candidates []nameTakenCandidate
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Code != tc.code {
					t.Fatalf("missing launch error code: %s", rec.Body.String())
				}
				if rec.Code == 409 && (len(res.Candidates) != 1 || res.Candidates[0].PaneID != "old:p1@node") {
					t.Fatalf("wrong conflict candidates: %+v", res.Candidates)
				}
			}
			sp.mu.Lock()
			w := *sp.st.Workers["wk"]
			sp.mu.Unlock()
			var ws, pane string
			if tc.ws != "" {
				ws, pane = tc.ws+"@node", tc.ws+":p1@node"
			}
			if w.Status != tc.status || w.WorkspaceID != ws || w.PaneID != pane || w.Session != tc.session || w.Ended != (tc.status == "failed") {
				t.Fatalf("unexpected worker: %+v", w)
			}
			node.mu.Lock()
			defer node.mu.Unlock()
			var want []string
			if tc.closeNew {
				want = []string{"new"}
			}
			if !slices.Equal(node.closedWS, want) || len(hub.closedWS) != 0 {
				t.Fatalf("closed workspaces: node=%v want %v, hub=%v", node.closedWS, want, hub.closedWS)
			}
		})
	}
}
