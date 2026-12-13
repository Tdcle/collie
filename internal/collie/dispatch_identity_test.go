package collie

import (
	"strings"
	"testing"
	"time"
)

func TestDispatchProjectCandidatesAndPin(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	res := f.post(t, "spawn", map[string]string{"task": "check repo"}, 400)
	msg := res["error"].(string)
	if !strings.Contains(msg, "--project-id project") || !strings.Contains(msg, "--project-id other") || len(f.sp.st.Workers) != 0 {
		t.Fatal(msg)
	}
	f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "machine": "other-machine"}, 400)
	f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "cwd": "C:/unrelated"}, 400)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	res = f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "kind": "codex", "name": "pinned"}, 202)
	id := f.sp.st.Workers["pinned"].Identity
	if id == nil || id.Machine != "win" || id.ProjectID != "project" || id.Sources["kind"] != "explicit" || id.Sources["cwd"] != "project" {
		t.Fatal(res)
	}
	a, err := f.sp.ledger.GetAttempt(res["attempt_id"].(string))
	if err != nil || a.Identity == nil || a.Identity.Cwd != id.Cwd {
		t.Fatal(a, err)
	}
	f.hub.fleet.detach("win", nil)
	f.post(t, "spawn", map[string]string{"machine": "win", "task": "work"}, 400)
}

func TestDriverScopeAndStaleQuota(t *testing.T) {
	f := newRuntimeFixture(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CODEX_API_KEY", "test-a")
	one := f.node.scopeFor("codex")
	t.Setenv("CODEX_API_KEY", "test-b")
	two := f.node.scopeFor("codex")
	if one.key("win") == two.key("win") || one.key("win") == one.key("hub") || strings.Contains(one.Account, "test-") {
		t.Fatal("account isolation")
	}
	prev := AgentQuota{Kind: "codex", Scope: &one, Status: "exhausted", UpdatedAt: time.Now()}
	if got := mergeStaleAgentQuota(prev, AgentQuota{Scope: &two, Status: "error"}, time.Now()); got.Status != "error" {
		t.Fatal(got)
	}
	f.hub.dispatchQuota = func(string) (MachineQuota, bool) { return MachineQuota{Agents: []AgentQuota{prev}}, true }
	f.machine.Agents = []string{"codex", "claude"}
	f.machine.EngineCaps = []string{engineCapability}
	f.post(t, "spawn", map[string]string{"kind": "codex", "machine": "win", "task": "work"}, 400)
	if len(f.sp.st.Workers) != 0 {
		t.Fatal("explicit engine replaced")
	}
	prev.UpdatedAt = time.Now().Add(-time.Hour)
	if bad, _ := f.hub.isAgentUnusableForDispatch("win", "codex"); bad {
		t.Fatal("stale quota blocked launch")
	}
	info := ModelInfo{Kind: "codex", Scope: &two, Models: []ModelOpt{{ID: "b", Efforts: []string{"low"}}}}
	if info.check("a", "") == nil || info.check("b", "high") == nil || info.check("b", "low") != nil {
		t.Fatal("unsupported capacity")
	}
}
