package collie

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestBuildContextRoleNoteFirstTurnOnly(t *testing.T) {
	note := "Line 1: 只做架构与代码审查\n\nLine 2: 严禁修改任何源码文件\nLine 3: 结论需附具体文件路径\nLine 4: should be truncated"

	// First turn without project binding still injects 1-3 line role constraints.
	pkt := BuildContext(ContextRequest{
		Brief:    "Review internal/collie/super.go",
		RoleName: "审稿人",
		RoleNote: note,
	})
	if !strings.Contains(pkt.Text, "Role constraints (审稿人):") {
		t.Fatalf("expected role constraint header, got %q", pkt.Text)
	}
	if !strings.Contains(pkt.Text, "Line 1:") || !strings.Contains(pkt.Text, "Line 2:") || !strings.Contains(pkt.Text, "Line 3:") {
		t.Fatalf("expected lines 1-3 in role constraints, got %q", pkt.Text)
	}
	if strings.Contains(pkt.Text, "Line 4:") {
		t.Fatalf("expected role constraints capped at 3 lines, got %q", pkt.Text)
	}

	// Subsequent turn (Previous != nil) must NOT re-inject role constraints.
	pkt2 := BuildContext(ContextRequest{
		Brief:    "Follow-up question",
		RoleName: "审稿人",
		RoleNote: note,
		Previous: map[string]int64{},
	})
	if strings.Contains(pkt2.Text, "Role constraints") {
		t.Fatalf("expected no role constraints on follow-up turn, got %q", pkt2.Text)
	}

	// First turn WITH project memory docs includes both role constraints and memory.
	pkt3 := BuildContext(ContextRequest{
		Binding:   ProjectBinding{ProjectID: "proj1"},
		Documents: []ProjectMemoryDoc{{ProjectMemoryKey: ProjectMemoryKey{ProjectID: "proj1", Layer: "current", Slug: "state"}, Rev: 1, Content: "Active branch main"}},
		Brief:     "Review code",
		RoleName:  "审稿人",
		RoleNote:  "只读审查，禁止写文件",
	})
	if !strings.Contains(pkt3.Text, "Role constraints (审稿人):\n只读审查，禁止写文件") || !strings.Contains(pkt3.Text, "Active branch main") {
		t.Fatalf("expected both role constraints and project memory, got %q", pkt3.Text)
	}
}

func TestRoleProfileCeilingMappingAndDriftProtection(t *testing.T) {
	// Validation of sandbox & permission ceiling in normalizeRoles.
	bad := []RoleProfile{{Name: "bad", Kind: "codex", Sandbox: "root-everything"}}
	if err := normalizeRoles(bad); err == nil {
		t.Fatal("expected unsupported sandbox error")
	}

	r1 := RoleProfile{Name: "审稿人", Kind: "codex", Note: "只读审查", Sandbox: "read-only", PermissionCeiling: "READ, inspect, read"}
	roles := []RoleProfile{r1}
	if err := normalizeRoles(roles); err != nil {
		t.Fatal(err)
	}
	r1 = roles[0]
	if r1.PermissionCeiling != "read,inspect" {
		t.Fatalf("unexpected normalized ceiling: %q", r1.PermissionCeiling)
	}

	// profileVersion must change when Sandbox or PermissionCeiling changes.
	r2 := r1
	r2.Sandbox = "workspace-write"
	if profileVersion(r1) == profileVersion(r2) {
		t.Fatal("expected profileVersion to change when Sandbox changes")
	}
	r3 := r1
	r3.PermissionCeiling = "read,edit"
	if profileVersion(r1) == profileVersion(r3) {
		t.Fatal("expected profileVersion to change when PermissionCeiling changes")
	}

	// Hard mapping to codex and agy OpenSpec & CLI args.
	sb, ap, mode, err := resolveDriverSandboxCeiling(appDriver, "read-only", "", []string{"read"})
	if err != nil || sb != "read-only" || ap != "never" || mode != "" {
		t.Fatalf("codex read-only mapping = (%q, %q, %q, %v)", sb, ap, mode, err)
	}
	sb, ap, mode, err = resolveDriverSandboxCeiling(acpDriver, "", "", []string{"read", "review"})
	if err != nil || sb != "read-only" || ap != "on-request" || mode != "plan" {
		t.Fatalf("agy read-only ceiling mapping = (%q, %q, %q, %v)", sb, ap, mode, err)
	}
	args, err := acpArgs(OpenSpec{Driver: acpDriver, Sandbox: sb, ApprovalPolicy: ap, Mode: mode})
	if err != nil {
		t.Fatalf("acpArgs failed for read-only ceiling: %v", err)
	}
	if !slices.Contains(args, "--sandbox") || slices.Contains(args, "--dangerously-skip-permissions") {
		t.Fatalf("unexpected acpArgs for read-only role: %#v", args)
	}
}

func TestSpawnRoleProfileCeilingAndNoteEndToEnd(t *testing.T) {
	f := newRuntimeFixture(t)
	f.machine.Agents = []string{"codex", "agy"}
	f.machine.EngineCaps = []string{identityCap, engineCapability, "agy:" + acpDriver + ":v1"}

	var openMu sync.Mutex
	var gotOpen OpenSpec
	origFactory := f.node.engines.factories[appDriver]
	f.node.engines.factories[appDriver] = func() EngineDriver {
		inner := origFactory()
		return &captureOpenDriver{EngineDriver: inner, onOpen: func(s OpenSpec) {
			openMu.Lock()
			gotOpen = s
			openMu.Unlock()
		}}
	}

	roRole := RoleProfile{
		Name:              "只读审稿",
		Kind:              "codex",
		Note:              "严格只读，不改动任何文件\n输出问题清单与行号",
		Sandbox:           "read-only",
		PermissionCeiling: "read",
	}
	f.sp.mu.Lock()
	f.sp.st.Settings.Roles = []RoleProfile{roRole}
	f.sp.mu.Unlock()

	ver := profileVersion(roRole)

	// Stale profile_version must be rejected.
	_ = f.post(t, "spawn", map[string]any{
		"machine": "win", "role": "只读审稿", "profile_version": "0000000000000000", "name": "ro-stale", "task": "audit",
	}, 400)

	// Valid profile_version succeeds and maps read-only sandbox + contract ceiling + frozen RoleNote.
	resp := f.post(t, "spawn", map[string]any{
		"machine": "win", "role": "只读审稿", "profile_version": ver, "name": "ro-auditor", "task": "audit repo",
	}, 202)
	taskID, _ := resp["task_id"].(string)
	f.sp.mu.Lock()
	w := f.sp.st.Workers["ro-auditor"]
	f.sp.mu.Unlock()
	if w == nil {
		t.Fatal("expected worker ro-auditor")
	}
	openMu.Lock()
	openedSandbox := gotOpen.Sandbox
	openMu.Unlock()
	if openedSandbox != "read-only" {
		t.Fatalf("expected OpenSpec.Sandbox=read-only delivered to driver, got %q", openedSandbox)
	}
	if w.RoleNote != roRole.Note {
		t.Fatalf("expected frozen RoleNote=%q, got %q", roRole.Note, w.RoleNote)
	}
	task, err := f.sp.ledger.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(task.PermissionCeiling, []string{"read"}) {
		t.Fatalf("expected DispatchContract.PermissionCeiling=[read], got %#v", task.PermissionCeiling)
	}
}

type captureOpenDriver struct {
	EngineDriver
	onOpen func(OpenSpec)
}

func (c *captureOpenDriver) Open(ctx context.Context, s OpenSpec) (SessionRef, error) {
	if c.onOpen != nil {
		c.onOpen(s)
	}
	return c.EngineDriver.Open(ctx, s)
}

func TestReadOnlySandboxFailClosedAndCodexResumeSandbox(t *testing.T) {
	// read-only + conflicting --mode default must fail-closed (never silently downgrade).
	if _, _, _, err := resolveDriverSandboxCeiling(acpDriver, "read-only", "default", nil); err == nil {
		t.Fatal("expected error for agy read-only + --mode default")
	}
	if _, _, _, err := resolveDriverSandboxCeiling(acpDriver, "", "default", []string{"read"}); err == nil {
		t.Fatal("expected error for agy read-only ceiling + --mode default")
	}
	if sb, ap, mode, err := resolveDriverSandboxCeiling(acpDriver, "read-only", "plan", nil); err != nil || sb != "read-only" || ap != "on-request" || mode != "plan" {
		t.Fatalf("expected agy read-only + plan to succeed, got (%q, %q, %q, %v)", sb, ap, mode, err)
	}
	if _, err := acpArgs(OpenSpec{Sandbox: "read-only", ApprovalPolicy: "on-request", Mode: "default"}); err == nil {
		t.Fatal("expected acpArgs defense-in-depth to reject read-only + default mode")
	}

	// Codex thread/resume must explicitly pass restricted sandbox when not danger-full-access.
	method, params := codexOpenParams(OpenSpec{ThreadID: "th-ro", Sandbox: "read-only", ApprovalPolicy: "never"})
	if method != "thread/resume" || params["sandbox"] != "read-only" {
		t.Fatalf("codex resume read-only = (%q, %#v)", method, params)
	}
	method, params = codexOpenParams(OpenSpec{ThreadID: "th-empty", Sandbox: ""})
	if method != "thread/resume" || params["sandbox"] != "workspace-write" {
		t.Fatalf("codex resume empty sandbox should default fail-closed to workspace-write, got (%q, %#v)", method, params)
	}
	method, params = codexOpenParams(OpenSpec{ThreadID: "th-full", Sandbox: "danger-full-access"})
	if method != "thread/resume" || params["sandbox"] != "danger-full-access" {
		t.Fatalf("codex resume danger-full-access = (%q, %#v)", method, params)
	}

	// roleMentionHint must include Sandbox and PermissionCeiling.
	hint := roleMentionHint("请 @审稿人 审查一下改动", []RoleProfile{{
		Name:              "审稿人",
		Kind:              "codex",
		Sandbox:           "read-only",
		PermissionCeiling: "read,inspect",
		Note:              "只读审查",
	}})
	if !strings.Contains(hint, "sandbox=read-only") || !strings.Contains(hint, "ceiling=read,inspect") {
		t.Fatalf("expected roleMentionHint to include sandbox and ceiling, got %q", hint)
	}
}
