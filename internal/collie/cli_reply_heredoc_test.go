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
		"anchor who/where/why in sentence 1",
		"weave worker",
		`"self-contained text"`,
	} {
		if !strings.Contains(routerDoc, want) {
			t.Fatalf("routerDoc missing %q", want)
		}
	}

	if !strings.Contains(dreamPrompt, "Write saved skills, notes, tasks, and rules in positive, self-contained form so fresh sessions can execute them standalone.") {
		t.Fatalf("dreamPrompt missing positive self-contained guidance")
	}
}
