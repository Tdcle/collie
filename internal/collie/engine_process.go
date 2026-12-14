package collie

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const engineCloseGrace = 2 * time.Second

type engineProcess struct {
	stdin, stdout       *os.File
	terminate           func()
	kill                func()
	closeStdinAfterTerm bool
	done                chan struct{}
	waitErr             error // published by done
	diagnostics         engineStderr
}

// Use our own pipes. Cmd.Wait may run as soon as the leader exits without
// racing a final stdout read or waiting on descriptors held by descendants.
func startEngineProcess(cmd *exec.Cmd) (*engineProcess, error) {
	childIn, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer childIn.Close()
	stdout, childOut, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	defer childOut.Close()
	stderr, childErr, err := os.Pipe()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	defer childErr.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childIn, childOut, childErr
	term, kill, err := startEngineTree(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		stderr.Close()
		return nil, err
	}
	var termOnce func()
	if term != nil {
		termOnce = sync.OnceFunc(term)
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	ledger := getDefaultProcessLedger()
	if ledger != nil && pid > 0 {
		ledger.Record(pid, cmd.Path)
	}
	p := &engineProcess{stdin: stdin, stdout: stdout, terminate: termOnce, kill: sync.OnceFunc(kill), done: make(chan struct{})}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		defer stderr.Close()
		p.diagnostics.collect(stderr)
	}()
	go func() {
		p.waitErr = cmd.Wait()
		p.kill()
		if ledger != nil && pid > 0 {
			ledger.Remove(pid)
		}
		<-stderrDone
		close(p.done)
	}()
	return p, nil
}

// stop closes stdin first by default, or sends SIGTERM before closing stdin
// when closeStdinAfterTerm is enabled (used by Pi so cleanup handlers run).
// A blocked pipe write must not prevent escalation.
func (p *engineProcess) stop() {
	timer := time.AfterFunc(engineCloseGrace, p.kill)
	defer timer.Stop()
	if p.closeStdinAfterTerm && p.terminate != nil {
		p.terminate()
		select {
		case <-p.done:
			_ = p.stdin.Close()
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	_ = p.stdin.Close()
	<-p.done
}

type engineStderr struct {
	mu   sync.Mutex
	tail string
}

const stderrLimit = 8192

// Discard whole overlong lines and suppress credential-bearing lines before
// retaining the tail. Never splice an unredacted suffix of a discarded line.
func (s *engineStderr) collect(src io.Reader) {
	r := bufio.NewReaderSize(src, stderrLimit)
	discard := false
	privateKey := false
	for {
		part, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			discard = true
			continue
		}
		if len(part) > 0 || discard {
			line := string(part)
			if discard {
				line = "[long stderr line omitted]\n"
			} else if privateKey || strings.Contains(line, "PRIVATE KEY-----") {
				if strings.Contains(line, "PRIVATE KEY-----") {
					privateKey = !strings.Contains(line, "-----END ")
				}
				line = "[redacted]\n"
			} else {
				line = redactEngineCredentials(line)
			}
			s.mu.Lock()
			s.tail += line
			if len(s.tail) > stderrLimit {
				s.tail = s.tail[len(s.tail)-stderrLimit:]
			}
			s.mu.Unlock()
		}
		discard = false
		if err != nil {
			return
		}
	}
}

var (
	redactBearerRe    = regexp.MustCompile(`(?i)\b(Bearer\s+|Basic\s+)([^\s"',;}\]]+)`)
	redactSKRe        = regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{12,}\b`)
	redactGitHubRe    = regexp.MustCompile(`\b(?:(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,})\b`)
	redactJWTRe       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	redactKVSecretRe  = regexp.MustCompile(`(?i)("?(?:api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|auth[_-]?token|client[_-]?secret|secret[_-]?key|password|passwd|private[_-]?key|cookie|set-cookie|x-api-key)"?\s*[:=]\s*"?)([^\s"',;}\]]{6,})("?)`)
	redactTokenAssign = regexp.MustCompile(`(?i)("?\btoken"?\s*=\s*"?)([^\s"',;}\]]{6,})("?)`)
	redactPEMRe       = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
)

// redactEngineCredentials replaces credential values in-place with [***] while
// preserving human-readable diagnostic semantics (e.g. "context token limit",
// "OAuth token expired", "rate limit").
func redactEngineCredentials(s string) string {
	if s == "" {
		return s
	}
	s = redactPEMRe.ReplaceAllString(s, "[***]")
	s = redactBearerRe.ReplaceAllString(s, "${1}[***]")
	s = redactJWTRe.ReplaceAllString(s, "[***]")
	s = redactSKRe.ReplaceAllString(s, "[***]")
	s = redactGitHubRe.ReplaceAllString(s, "[***]")
	s = redactKVSecretRe.ReplaceAllString(s, "${1}[***]${3}")
	s = redactTokenAssign.ReplaceAllString(s, "${1}[***]${3}")
	return s
}

func (s *engineStderr) appendLine(line string) {
	if line == "" {
		return
	}
	if len(line) > stderrLimit {
		line = "[long diagnostic line omitted]\n"
	} else if strings.Contains(line, "PRIVATE KEY-----") {
		line = "[redacted]\n"
	} else {
		line = redactEngineCredentials(line)
	}
	s.mu.Lock()
	s.tail += line
	if len(s.tail) > stderrLimit {
		s.tail = s.tail[len(s.tail)-stderrLimit:]
	}
	s.mu.Unlock()
}

func (s *engineStderr) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.tail)
}
