package collie

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplyHelpAndHeredocVerbatimGuidance(t *testing.T) {
	t.Parallel()

	var helpOut bytes.Buffer
	if _, err := parseReplyWithOutput([]string{"--help"}, nil, true, &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseReplyWithOutput(--help) err = %v, want flag.ErrHelp", err)
	}
	helpText := helpOut.String()
	for _, want := range []string{
		"usage: collie reply [flags] - <<'EOF'",
		`collie reply [flags] "short plain text"`,
		"single-quoted heredoc stdin (- <<'EOF')",
		"backticks (`), $, or multiple lines",
		"Example:",
		"-re string",
		"-opt value",
	} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("collie reply --help missing %q:\n%s", want, helpText)
		}
	}

	rawBody := "Updated `ROUTER.md` and `cli.go`.\nChecked $HOME and $(uname) verbatim.\n"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"explicit dash stdin", []string{"--re", "worker-1", "--opt", "Ship it", "-"}},
		{"implicit piped stdin", []string{"--re", "worker-1", "--opt", "Ship it"}},
	} {
		body, err := parseReply(tc.args, strings.NewReader(rawBody), false)
		if err != nil {
			t.Fatalf("%s: parseReply failed: %v", tc.name, err)
		}
		if body["text"] != rawBody {
			t.Fatalf("%s: text = %q, want verbatim %q", tc.name, body["text"], rawBody)
		}
	}

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	if !strings.Contains(string(readme), "collie reply [--re ID]") || !strings.Contains(string(readme), "- <<'EOF'") {
		t.Fatalf("README.md CLI reference missing heredoc collie reply example")
	}
}

func TestRouterAndDreamSelfContainedGuidance(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"- <<'EOF'",
		"backticks/`$`/multi-line Markdown",
		"self-contained",
		"Adjacent turns: skip recap and lead with the conclusion",
		"anchor who/where/why in sentence 1",
		"weave worker",
		"decisions or clear actionable next steps",
		`"self-contained text"`,
		"Project conventions and workflows belong in each repository's `AGENTS.md` and `.agents/skills/`, not Hub memory.",
	} {
		if !strings.Contains(routerDoc, want) {
			t.Fatalf("routerDoc missing %q", want)
		}
	}
	if strings.Contains(routerDoc, "project-memory") {
		t.Fatal("routerDoc still mentions project-memory")
	}

	if !strings.Contains(dreamPrompt, "Write saved skills, notes, tasks, and rules in positive, self-contained form so fresh sessions can execute them standalone.") {
		t.Fatalf("dreamPrompt missing positive self-contained guidance")
	}
}

func TestRouterDocSizeAndSingleEntryPerKind(t *testing.T) {
	t.Parallel()

	srv, sp := newTestServerEnv(t)
	_ = srv
	local := &Machine{ID: "", Name: "hub", Local: true, Online: true}

	// Default / non-claude RouterKind -> writes ROUTER.md + AGENTS.md (no CLAUDE.md) and <= 8 KB.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "antigravity"
	sp.mu.Unlock()
	if err := sp.writeRouterFilesFor(local); err != nil {
		t.Fatalf("writeRouterFilesFor(antigravity): %v", err)
	}
	dir := sp.routerDir()
	raw, err := os.ReadFile(filepath.Join(dir, "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	for _, want := range []string{"~12 KiB", "Skip already inlined", "Do not create a task index",
		"user-defined terms in topic notes", "check them before heavy work", "context and cache via send or spawn --resume", "independent review, verification or unrelated work",
		"[Workflow:"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("rendered router instructions missing %q", want)
		}
	}
	if len(raw) > 8<<10 {
		t.Fatalf("rendered ROUTER.md = %d bytes, want <= 8192 bytes", len(raw))
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatalf("expected AGENTS.md for antigravity router: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Fatalf("expected CLAUDE.md to be absent for antigravity router, got err=%v", err)
	}

	// Switching RouterKind to claude -> writes ROUTER.md + CLAUDE.md and removes stale AGENTS.md.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.mu.Unlock()
	if err := sp.writeRouterFilesFor(local); err != nil {
		t.Fatalf("writeRouterFilesFor(claude): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatalf("expected CLAUDE.md for claude router: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("expected stale AGENTS.md to be removed for claude router, got err=%v", err)
	}

	// Long Windows binary path + long WorkerCwd must still stay well under the 8 KB budget.
	sp.bin = `C:\Users\Administrator\AppData\Local\Temp\go-build3847291023456789\b001\collie.test.exe`
	sp.mu.Lock()
	sp.st.Settings.WorkerCwd = `C:\Users\Administrator\Documents\ChatGPT\Collie\workspace`
	sp.mu.Unlock()
	if err := sp.writeRouterFilesFor(local); err != nil {
		t.Fatalf("writeRouterFilesFor(long windows paths): %v", err)
	}
	rawWin, err := os.ReadFile(filepath.Join(dir, "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md (long windows paths): %v", err)
	}
	if len(rawWin) > 8<<10 {
		t.Fatalf("rendered ROUTER.md (long windows paths) = %d bytes, want <= 8192 bytes", len(rawWin))
	}
}
