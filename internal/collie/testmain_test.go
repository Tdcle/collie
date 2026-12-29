package collie

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

// Re-executed engine fixtures only need their mode and scratch directory.
func isolateTestHome() string {
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(strings.ToUpper(key), "COLLIE_") && key != mockEngineEnv && key != "COLLIE_TEST_ENGINE_DIR" {
			if err := os.Unsetenv(key); err != nil {
				panic(err)
			}
		}
	}
	// The parent owns all child homes, including helpers that call os.Exit
	// or get killed by cancellation tests before their own cleanup can run.
	home, err := os.MkdirTemp(os.Getenv("GO_TEST_COLLIE_TMP"), "collie-test-home-*")
	if err != nil {
		panic(err)
	}
	if err = os.Setenv("COLLIE_HOME", home); err != nil {
		panic(err)
	}
	return home
}

func TestMain(m *testing.M) {
	home := isolateTestHome()
	if err := os.Setenv("GO_TEST_COLLIE_TMP", home); err != nil {
		panic(err)
	}
	code := 0
	if mode := os.Getenv(mockEngineEnv); mode != "" {
		if err := mockEngine(mode); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 2
		}
	} else {
		// Concurrent WAL setup saturates Windows disk I/O long before all
		// logical CPUs are busy. Explicit -parallel still wins at flag.Parse.
		if runtime.GOOS == "windows" && runtime.GOMAXPROCS(0) > 8 {
			if err := flag.Set("test.parallel", "8"); err != nil {
				panic(err)
			}
		}
		code = m.Run()
	}
	os.RemoveAll(home)
	os.Exit(code)
}

func TestIsolatedTestHome(t *testing.T) {
	for _, k := range []string{"COLLIE_HOME", "COLLIE_ROUTER", "COLLIE_TEST_ENGINE_DIR_EXTRA", "COLLIE_TEST_ENGINE_DIR", mockEngineEnv} {
		t.Setenv(k, "fixture")
	}
	home := isolateTestHome()
	defer os.RemoveAll(home)
	files, err := os.ReadDir(home)
	if err != nil || len(files) != 0 || home == "fixture" || os.Getenv("COLLIE_HOME") != home ||
		os.Getenv("COLLIE_ROUTER") != "" || os.Getenv("COLLIE_TEST_ENGINE_DIR_EXTRA") != "" ||
		os.Getenv(mockEngineEnv) != "fixture" || os.Getenv("COLLIE_TEST_ENGINE_DIR") != "fixture" {
		t.Fatalf("isolation failed in %q: %v", home, err)
	}
}
