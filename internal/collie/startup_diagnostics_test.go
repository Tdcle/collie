package collie

import (
	"strings"
	"testing"
)

func TestStartupDiagnosticBoundaries(t *testing.T) {
	for _, s := range []string{"● Example\r\nYour session has expired", "~~~~text\nPress Esc to cancel\n~~~\n■ Login timed out\n~~~~", "• Example\nSelect login method\n1. Google OAuth"} {
		if got := startupLoginWall(s); got != "" {
			t.Errorf("%q: %s", s, got)
		}
		if got := agentStopLine(s, ""); got != "" {
			t.Errorf("worker %q: %s", s, got)
		}
	}
	if startupLoginWall("Select login method\n1. Google OAuth") == "" {
		t.Fatal("missing chooser")
	}
	if got := startupFailure("PS C:\\demo> codex\r\nError: Invalid config"); got != "Error: Invalid config" {
		t.Fatal(got)
	}
	if got := startupFailure("Error: shell initialization failed\nOpenAI Codex\n? for shortcuts"); got != "" {
		t.Fatal(got)
	}
	if got := deathReason("bash: dircolors: command not found\nbash: codex: command not found"); !strings.Contains(got, "codex") {
		t.Fatal(got)
	}
}
