package collie

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMainCommandRouting(t *testing.T) {
	// Fail at the first Hub filesystem operation if a case enters serve().
	blocked := filepath.Join(t.TempDir(), "blocked-hub-home")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLLIE_TEST_ENGINE_DIR", blocked)
	t.Setenv(mockEngineEnv, "cli-main")
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"sub"}, 1, `unknown command "sub"`},
		{[]string{"typo", "--help"}, 1, `unknown command "typo"`},
		{nil, 1, "blocked-hub-home"},
		{[]string{"--addr", "127.0.0.1:0"}, 1, "blocked-hub-home"},
		{[]string{"serve", "--help"}, 0, "usage: collie [serve]"},
		{[]string{"--help"}, 0, "usage: collie [serve]"},
		{[]string{"node", "--help"}, 0, "usage: collie node"},
		{[]string{"daemon"}, 2, "usage: collie daemon"},
		{[]string{"queue", "--help"}, 0, "usage: collie queue list"},
		{[]string{"-v"}, 0, "collie test-version"},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], tc.args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		got := stderr.String()
		if tc.args != nil && tc.args[0] == "-v" {
			got = stdout.String()
		}
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || !strings.Contains(got, tc.want) {
			t.Errorf("args %q: %v, stdout=%q stderr=%q", tc.args, err, stdout.String(), stderr.String())
		}
	}
}
