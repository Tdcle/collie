package collie

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const patFile = "github.pat"

type githubStatus struct {
	Configured bool   `json:"configured"`
	Masked     string `json:"masked"`
	Login      string `json:"login"`
	TestedAt   string `json:"tested_at"`
	OK         bool   `json:"ok"`
	ErrorCode  string `json:"error_code"`
}

// Each credential generation owns its own cache. An in-flight request can
// never repopulate the cache of a replacement token.
type githubState struct {
	mu          sync.Mutex
	fingerprint [32]byte
	status      githubStatus
	client      *githubClient
	transport   http.RoundTripper
}

func secretsDir(home string) string {
	base := os.Getenv("COLLIE_HOME")
	if base == "" {
		base = filepath.Join(home, ".collie")
	}
	return filepath.Join(base, "secrets")
}

func regularPAT(dir string) (os.FileInfo, error) {
	for _, p := range []string{filepath.Dir(dir), dir, filepath.Join(dir, patFile)} {
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !safeFileComponents(p) || info.Mode()&os.ModeSymlink != 0 {
			return nil, os.ErrPermission
		}
		if p == filepath.Join(dir, patFile) {
			if !info.Mode().IsRegular() {
				return nil, os.ErrPermission
			}
			return info, nil
		}
		if !info.IsDir() {
			return nil, os.ErrPermission
		}
	}
	return nil, os.ErrPermission
}

func validPAT(v string) bool {
	if len(v) == 0 || len(v) > 4096 {
		return false
	}
	for _, c := range v {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func readPAT(dir string) (string, error) {
	info, err := regularPAT(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	f, err := os.Open(filepath.Join(dir, patFile))
	if err != nil {
		return "", err
	}
	defer f.Close()
	if got, err := f.Stat(); err != nil || !os.SameFile(info, got) {
		return "", os.ErrPermission
	}
	b, err := io.ReadAll(io.LimitReader(f, 4098))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 4097 || !validPAT(token) {
		return "", os.ErrInvalid
	}
	return token, nil
}

func replacePAT(dir, token string) error {
	_, err := regularPAT(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(dir, patFile)
	if token == "" {
		if err != nil {
			return nil
		}
		return os.Remove(path)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if _, err = regularPAT(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	// Anchor create, rename and cleanup to the same directory handle.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(dir)
	if err != nil || !os.SameFile(actual, current) || current.Mode()&os.ModeSymlink != 0 {
		return os.ErrPermission
	}
	name := ".pat-" + uuid4()
	tmp, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		if _, err = tmp.WriteString(token); err == nil {
			err = tmp.Sync()
		}
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(name, patFile)
}

func (g *githubState) reset(token string) {
	g.client = &githubClient{transport: g.transport}
	g.fingerprint = sha256.Sum256([]byte(token))
	g.status = githubStatus{Configured: token != ""}
	if token != "" {
		g.status.Masked = "********"
	}
}

func (s *Server) githubSessionLocked() (githubSession, string) {
	token, err := readPAT(secretsDir(s.home))
	if err != nil {
		return githubSession{}, "secret_unavailable"
	}
	g := &s.github
	if g.client == nil || sha256.Sum256([]byte(token)) != g.fingerprint {
		g.reset(token)
	}
	return githubSession{g.client, token}, ""
}

func (s *Server) githubSession() (githubSession, string) {
	s.github.mu.Lock()
	defer s.github.mu.Unlock()
	return s.githubSessionLocked()
}

func githubDecode(r *http.Request, v any) bool {
	d := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (s *Server) githubToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	g := &s.github
	g.mu.Lock()
	defer g.mu.Unlock()
	sess, code := s.githubSessionLocked()
	fail := func(code string) {
		st := g.status
		st.OK = false
		st.ErrorCode = code
		writeJSON(w, githubHTTPStatus(code), st)
	}
	if code != "" {
		fail(code)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if err := replacePAT(secretsDir(s.home), ""); err != nil {
			fail("secret_unavailable")
			return
		}
		g.reset("")
	case http.MethodPut, http.MethodPost:
		if r.Method == http.MethodPut {
			var req struct {
				Token string `json:"token"`
			}
			if !githubDecode(r, &req) || !validPAT(req.Token) {
				fail("invalid_token")
				return
			}
			sess.token = req.Token
		}
		if sess.token == "" {
			fail("token_required")
			return
		}
		var user struct {
			Login string `json:"login"`
		}
		resp, code := sess.get(r.Context(), "/user", 0)
		if code == "" && (json.Unmarshal(resp.data, &user) != nil || user.Login == "" || len(user.Login) > 100 || strings.Contains(user.Login, sess.token)) {
			code = "github_response"
		}
		tested := time.Now().UTC().Format(time.RFC3339)
		if code != "" {
			if r.Method == http.MethodPost {
				g.status.TestedAt = tested
				g.status.OK = false
				g.status.ErrorCode = code
			}
			fail(code)
			return
		}
		if r.Method == http.MethodPut {
			if err := replacePAT(secretsDir(s.home), sess.token); err != nil {
				fail("secret_unavailable")
				return
			}
			g.reset(sess.token)
		}
		g.status.TestedAt, g.status.Login, g.status.OK, g.status.ErrorCode = tested, user.Login, true, ""
	}
	writeJSON(w, 200, g.status)
}
