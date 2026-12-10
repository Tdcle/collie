package collie

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPiRegistrationAndArgs(t *testing.T) {
	if !slices.Contains(agentKinds, "pi") {
		t.Fatalf("agentKinds missing pi: %v", agentKinds)
	}
	if agentNames["pi"] != "Pi" {
		t.Fatalf("agentNames[pi] = %q, want Pi", agentNames["pi"])
	}
	if kinds["pi"] != "pi" {
		t.Fatalf("kinds[pi] = %q, want pi", kinds["pi"])
	}
	gotHeader := parseAgentsHeader(agentsHeader([]string{"claude", "codex", "pi"}))
	if !reflect.DeepEqual(gotHeader, []string{"claude", "codex", "pi"}) {
		t.Fatalf("parseAgentsHeader round-trip = %v", gotHeader)
	}

	if got := modelArgs("pi", "openai-codex/gpt-6.2-sol", "high"); !reflect.DeepEqual(got, []string{"--model", "openai-codex/gpt-6.2-sol", "--thinking", "high"}) {
		t.Fatalf("modelArgs(pi) = %v", got)
	}
	if got := bypassArgs("pi"); !reflect.DeepEqual(got, []string{"--approve"}) {
		t.Fatalf("bypassArgs(pi) = %v", got)
	}
	if got := withBypass([]string{"--model", "gpt-6.2-sol"}, "pi", false); !reflect.DeepEqual(got, []string{"--model", "gpt-6.2-sol", "--approve"}) {
		t.Fatalf("withBypass(pi, ask=false) = %v", got)
	}
	if got := withBypass([]string{"--model", "gpt-6.2-sol"}, "pi", true); !reflect.DeepEqual(got, []string{"--model", "gpt-6.2-sol"}) {
		t.Fatalf("withBypass(pi, ask=true) = %v", got)
	}
	if got := resumeArgs("pi", "12345678-1234-1234-1234-123456789abc"); !reflect.DeepEqual(got, []string{"--session", "12345678-1234-1234-1234-123456789abc"}) {
		t.Fatalf("resumeArgs(pi) = %v", got)
	}
	if got := resumedSessionArg("pi", []string{"--session", "12345678-1234-1234-1234-123456789abc"}); got != "12345678-1234-1234-1234-123456789abc" {
		t.Fatalf("resumedSessionArg(pi) = %q", got)
	}
	if got := explicitSessionArg("pi", []string{"--session-id=abcdef01-2345-6789-abcd-ef0123456789"}); got != "abcdef01-2345-6789-abcd-ef0123456789" {
		t.Fatalf("explicitSessionArg(pi) = %q", got)
	}
	if !titleLooksLikeAgent("π - Collie", "pi") {
		t.Fatalf("titleLooksLikeAgent should recognize pi TUI title")
	}
	if !isDesktopOrHelperProc("pi", []string{"pi", "-p", "hello"}) {
		t.Fatalf("pi -p should be classified as non-interactive helper")
	}
	if !isDesktopOrHelperProc("pi", []string{"pi", "--list-models", "--offline"}) {
		t.Fatalf("pi --list-models should be classified as non-interactive helper")
	}
	if isDesktopOrHelperProc("pi", []string{"pi", "--model", "openai-codex/gpt-6.2-sol"}) {
		t.Fatalf("interactive pi should not be classified as helper")
	}
}

func TestFindBinPlatformPi(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".pi", "agent", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wantName := "pi"
	if runtime.GOOS == "windows" {
		wantName = "pi.cmd"
	}
	wantPath := filepath.Join(binDir, wantName)
	if err := os.WriteFile(wantPath, []byte("echo pi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if got := findBinPlatform("pi", home); got != wantPath {
		t.Fatalf("findBinPlatform(pi) = %q, want %q", got, wantPath)
	}
}

func TestParsePiModelList(t *testing.T) {
	raw := `
provider      model          context  max-out  thinking  images
openai-codex  gpt-6.2-sol    500K     128K     yes       yes
anthropic     claude-haiku   200K     8K       no        yes
openai-codex  gpt-6.2-sol    500K     128K     yes       yes
`
	got := parsePiModelList(raw)
	if len(got) != 2 {
		t.Fatalf("parsePiModelList len = %d, want 2: %+v", len(got), got)
	}
	if got[0].ID != "openai-codex/gpt-6.2-sol" || got[0].Label != "gpt-6.2-sol" || got[0].Note != "openai-codex · 500K" {
		t.Fatalf("model[0] = %+v", got[0])
	}
	if !reflect.DeepEqual(got[0].Efforts, piThinkingLevels) {
		t.Fatalf("model[0].Efforts = %v, want %v", got[0].Efforts, piThinkingLevels)
	}
	if got[1].ID != "anthropic/claude-haiku" || len(got[1].Efforts) != 0 {
		t.Fatalf("model[1] = %+v", got[1])
	}
}

func TestPiTranscriptAndDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	cwd := filepath.Join(home, "work", "demo")
	sid := "11111111-2222-3333-4444-555555555555"
	slug := piCwdSlug(cwd)
	sessDir := filepath.Join(home, ".pi", "agent", "sessions", slug)
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessPath := filepath.Join(sessDir, "2026-12-10T05-20-00-000Z_"+sid+".jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"` + sid + `","timestamp":"2026-12-10T05:20:00.000Z","cwd":"` + filepath.ToSlash(cwd) + `"}`,
		`{"type":"model_change","id":"m1","parentId":null,"timestamp":"2026-12-10T05:20:00.000Z","provider":"openai-codex","modelId":"gpt-6.2-sol"}`,
		`{"type":"session_info","id":"s1","parentId":"m1","timestamp":"2026-12-10T05:20:01.000Z","name":"Fix pi auth"}`,
		`{"type":"message","id":"u1","parentId":"s1","timestamp":"2026-12-10T05:20:02.000Z","message":{"role":"user","content":"Check README.md","timestamp":1765344002000}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-10T05:20:03.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"let me read"},{"type":"toolCall","id":"call_1","name":"read","arguments":{"path":"README.md"}},{"type":"text","text":"Checking README now."}],"provider":"openai-codex","model":"gpt-6.2-sol","usage":{"input":1200,"output":300,"cacheRead":500,"cacheWrite":0,"totalTokens":2000},"stopReason":"toolUse","timestamp":1765344003000}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-10T05:20:04.000Z","message":{"role":"toolResult","toolCallId":"call_1","toolName":"read","content":[{"type":"text","text":"# Demo"}],"isError":false,"timestamp":1765344004000}}`,
		`{"type":"message","id":"b1","parentId":"r1","timestamp":"2026-12-10T05:20:05.000Z","message":{"role":"bashExecution","command":"go test ./...","output":"ok","exitCode":0,"timestamp":1765344005000}}`,
	}
	if err := os.WriteFile(sessPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := &Server{home: home}
	if p, f := s.findTranscript("pi", "path", sessPath, "", ""); p != sessPath || f != "pi" {
		t.Fatalf("findTranscript(path) = (%q, %q)", p, f)
	}
	if p, f := s.findTranscript("pi", "id", sid, "", ""); p != sessPath || f != "pi" {
		t.Fatalf("findTranscript(id) = (%q, %q)", p, f)
	}
	if p, f := s.findTranscript("pi", "", "", "", cwd); p != sessPath || f != "pi" {
		t.Fatalf("findTranscript(cwd) = (%q, %q)", p, f)
	}
	if p, f := s.findTranscriptByExplicitID("pi", sid); p != sessPath || f != "pi" {
		t.Fatalf("findTranscriptByExplicitID = (%q, %q)", p, f)
	}

	gotID, gotCwd, gotName := piSessionMeta(sessPath)
	if gotID != sid || gotCwd != filepath.ToSlash(cwd) || gotName != "Fix pi auth" {
		t.Fatalf("piSessionMeta = (%q, %q, %q)", gotID, gotCwd, gotName)
	}

	tr := newTranscript(sessPath, "pi")
	tr.update()
	msgs := tr.view()
	if len(msgs) != 4 {
		t.Fatalf("len(msgs) = %d, want 4: %+v", len(msgs), msgs)
	}
	if msgs[0].Kind != "user" || msgs[0].Text != "Check README.md" {
		t.Fatalf("msgs[0] = %+v", msgs[0])
	}
	if msgs[1].Kind != "tool" || msgs[1].Name != "read" || msgs[1].Output != "# Demo" || msgs[1].Error {
		t.Fatalf("msgs[1] = %+v", msgs[1])
	}
	if msgs[2].Kind != "assistant" || msgs[2].Text != "Checking README now." {
		t.Fatalf("msgs[2] = %+v", msgs[2])
	}
	if msgs[3].Kind != "tool" || msgs[3].Name != "bash" || msgs[3].Input != "go test ./..." || msgs[3].Output != "ok" {
		t.Fatalf("msgs[3] = %+v", msgs[3])
	}

	usage := contextUsage(sessPath, "pi", 0)
	if usage.Used != 2000 {
		t.Fatalf("contextUsage(pi).Used = %d, want 2000", usage.Used)
	}

	rows := s.piCLIRows()
	if len(rows) != 1 || rows[0].kind != "pi" || rows[0].session != sid || rows[0].title != "Fix pi auth" {
		t.Fatalf("piCLIRows = %+v", rows)
	}
}
