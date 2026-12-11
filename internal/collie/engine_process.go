package collie

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const engineCloseGrace = 2 * time.Second

type engineProcess struct {
	stdin, stdout *os.File
	kill          func()
	done          chan struct{}
	waitErr       error // published by done
	diagnostics   engineStderr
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
	kill, err := startEngineTree(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		stderr.Close()
		return nil, err
	}
	p := &engineProcess{stdin: stdin, stdout: stdout, kill: sync.OnceFunc(kill), done: make(chan struct{})}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		defer stderr.Close()
		p.diagnostics.collect(stderr)
	}()
	go func() {
		p.waitErr = cmd.Wait()
		p.kill()
		<-stderrDone
		close(p.done)
	}()
	return p, nil
}

// stop closes stdin first. A blocked pipe write must not prevent escalation.
func (p *engineProcess) stop() {
	timer := time.AfterFunc(engineCloseGrace, p.kill)
	defer timer.Stop()
	p.stdin.Close()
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
			} else if privateKey || sensitiveEngineLine(line) {
				if strings.Contains(line, "PRIVATE KEY-----") {
					privateKey = !strings.Contains(line, "-----END ")
				}
				line = "[redacted]\n"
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

func sensitiveEngineLine(line string) bool {
	line = strings.ToLower(line)
	for _, key := range []string{"bearer", "authorization", "token", "sk-", "api_key", "api-key", "apikey", "password", "secret", "cookie", "private key", "credential"} {
		if strings.Contains(line, key) {
			return true
		}
	}
	return false
}

func (s *engineStderr) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.tail)
}
