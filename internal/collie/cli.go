package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The same binary doubles as the tool surface for router and worker sessions:
// `collie reply|spawn|send|report|show|list|timer|…` talk to the local server.

var cliCommands = map[string]func([]string) error{
	"reply": cliReply, "spawn": cliSpawn, "send": cliSend, "receipt": cliReceipt, "queue": cliQueue, "report": cliReport,
	"accept": func(args []string) error { return cliReview("accept", args) }, "rework": func(args []string) error { return cliReview("rework", args) },
	"subscribe": cliSubscribe, "stop": cliStop, "answer": cliAnswer, "show": cliShow, "list": cliList,
	"timer": cliTimer, "say": cliSay, "hook": cliHook, "pair": cliPair, "exec": cliExec,
	"eval": cliEval, "ledger": cliLedger, "db": cliDB, "backup": cliBackup, "restore": cliRestore,
}

func collieDir() string {
	if d := os.Getenv("COLLIE_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".collie")
}

func runCLI(cmd string, args []string) {
	if err := cliCommands[cmd](args); err != nil {
		fmt.Fprintln(os.Stderr, "collie "+cmd+":", err)
		os.Exit(1)
	}
}

// Only clients targeting the configured Collie Hub share this transport.
var hubDirectTransport = sync.OnceValue(func() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return tr
})

const cliReconnectWindow = 3500 * time.Millisecond

var errCLIAddrMissing = errors.New("collie server addr missing")

type cliAddrMissingError struct {
	dir string
}

func (e cliAddrMissingError) Error() string {
	return fmt.Sprintf("collie server is not running (no %s/addr)", e.dir)
}

func (e cliAddrMissingError) Is(target error) bool {
	return target == errCLIAddrMissing
}

func cliReconnectError(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	// Go's syscall.ECONNREFUSED on Windows is a synthetic APPLICATION_ERROR, not 10061.
	var errno syscall.Errno
	if errors.As(err, &errno) && (errno == 10061 || errno == 10054 || errno == 10053) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial" && op.Net == "unix" && errors.Is(err, syscall.ENOENT)
}

func doCLIAttempt(client *http.Client, ctx context.Context, req *http.Request) (resp *http.Response, gotConn, gotResponse bool, err error) {
	var conn, respByte atomic.Bool
	trace := &httptrace.ClientTrace{
		GotConn:              func(httptrace.GotConnInfo) { conn.Store(true) },
		GotFirstResponseByte: func() { respByte.Store(true) },
	}
	resp, err = client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	return resp, conn.Load(), respByte.Load(), err
}

func sleepCLIReconnect(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return false
	case <-timer.C:
		return true
	}
}

// doCLIRequestWithTarget shares the 3.5s hot-restart reconnect window across
// transient missing/empty addr files (when token exists) and pre-connect dial
// errors against a stale port, re-reading the target address on each backoff
// step while strictly refusing to replay non-idempotent writes once a
// connection has been acquired.
func doCLIRequestWithTarget(
	client *http.Client,
	ctx context.Context,
	method string,
	resolveTarget func() (base, token string, err error),
	buildReq func(base, token string) (*http.Request, error),
) (resp *http.Response, targetErr error, reqErr error) {
	return doCLIRequestWithWindow(client, ctx, cliReconnectWindow, method, resolveTarget, buildReq)
}

func doCLIRequestWithWindow(
	client *http.Client,
	ctx context.Context,
	window time.Duration,
	method string,
	resolveTarget func() (base, token string, err error),
	buildReq func(base, token string) (*http.Request, error),
) (resp *http.Response, targetErr error, reqErr error) {
	deadline := time.Now().Add(window)
	readOnly := method == http.MethodGet || method == http.MethodHead
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, 800*time.Millisecond) {
		base, tok, err := resolveTarget()
		if err != nil {
			if !errors.Is(err, errCLIAddrMissing) || delay >= time.Until(deadline) {
				return nil, err, nil
			}
			if !sleepCLIReconnect(ctx, delay) {
				return nil, nil, ctx.Err()
			}
			continue
		}
		req, err := buildReq(base, tok)
		if err != nil {
			return nil, err, nil
		}
		resp, gotConn, gotResponse, err := doCLIAttempt(client, ctx, req)
		if err == nil || resp != nil || gotResponse || (gotConn && !readOnly) ||
			!cliReconnectError(err) || delay >= time.Until(deadline) {
			return resp, nil, err
		}
		if !sleepCLIReconnect(ctx, delay) {
			return nil, nil, ctx.Err()
		}
	}
}

func cliRequest(method, path string, body any) (*http.Response, error) {
	var bodyBytes []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode CLI request body: %w", err)
		}
		bodyBytes = b
	}
	var routerGrant string
	if cwd, _ := os.Getwd(); strings.HasPrefix(path, "/api/super/") && samePath(cwd, filepath.Join(collieDir(), "router")) {
		if grant, e := os.ReadFile(filepath.Join(cwd, routerCLIGrantFile)); e == nil && len(grant) == 64 {
			routerGrant = string(grant)
		}
	}
	buildReq := func(base, tok string) (*http.Request, error) {
		var rd io.Reader
		if bodyBytes != nil {
			rd = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequest(method, base+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		if routerGrant != "" {
			req.Header.Set("X-Collie-Router-CLI", routerGrant)
		}
		return req, nil
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: hubDirectTransport()}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > 0 && (next.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(next.URL.Host, via[0].URL.Host)) {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many Hub redirects")
		}
		return nil
	}
	resp, targetErr, reqErr := doCLIRequestWithTarget(client, context.Background(), method, cliTarget, buildReq)
	if targetErr != nil {
		return nil, targetErr
	}
	if reqErr != nil {
		return nil, fmt.Errorf("collie server unreachable: %w", reqErr)
	}
	return resp, nil
}

func cliCall(method, path string, body any) ([]byte, error) {
	resp, err := cliRequest(method, path, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		out, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return nil, err
		}
		var e struct{ Error string }
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		msg := strings.TrimSpace(string(out))
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		prefix := strings.ToLower(msg[:min(32, len(msg))])
		if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml") ||
			strings.HasPrefix(prefix, "<!doctype html") || strings.HasPrefix(prefix, "<html") ||
			strings.HasPrefix(prefix, "<head") || strings.HasPrefix(prefix, "<body") || strings.HasPrefix(prefix, "<title") {
			return nil, fmt.Errorf("HTTP %s (HTML error page; check Hub address or reverse proxy)", resp.Status)
		}
		if msg == "" {
			return nil, fmt.Errorf("HTTP %s", resp.Status)
		}
		return nil, errors.New(msg)
	}
	return io.ReadAll(resp.Body)
}

// cliTarget finds the hub: on a computer joined with `collie node`, its hub
// (with this computer's token); otherwise the hub running on this machine.
func cliTarget() (base, token string, err error) {
	if c, ok := loadNodeConfig(); ok {
		return strings.TrimRight(c.Hub, "/"), c.Token, nil
	}
	dir := collieDir()
	tok, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		return "", "", fmt.Errorf("no token in %s (is the collie server set up?)", dir)
	}
	addr, err := os.ReadFile(filepath.Join(dir, "addr"))
	if err != nil {
		return "", "", cliAddrMissingError{dir: dir}
	}
	a := strings.TrimSpace(string(addr))
	if a == "" {
		return "", "", cliAddrMissingError{dir: dir}
	}
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	return strings.TrimRight(a, "/"), strings.TrimSpace(string(tok)), nil
}

// cliPair prints a one-time code: a QR code for a phone, or the command that
// joins another computer.
func cliPair(args []string) error {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	computer := fs.Bool("computer", false, "pair another computer instead of a phone")
	fs.Parse(args)
	kind := "browser"
	if *computer {
		kind = "machine"
	}
	b, err := cliCall("POST", "/api/pair/new", map[string]any{"kind": kind})
	if err != nil {
		return err
	}
	var r struct {
		Code      string   `json:"code"`
		Addresses []string `json:"addresses"`
	}
	json.Unmarshal(b, &r)
	if len(r.Addresses) == 0 {
		return fmt.Errorf("hub has no address")
	}
	if *computer {
		addr := r.Addresses[0]
		fmt.Printf("\n  在要加入的电脑上运行（10 分钟内有效，只能用一次）：\n\n")
		fmt.Printf("  macOS / Linux:\n    curl -fsSL https://raw.githubusercontent.com/%s/main/docs/install.sh | sh -s -- node --hub %s --code %s\n\n", releaseRepo(), addr, r.Code)
		fmt.Printf("  Windows (PowerShell):\n    powershell -ExecutionPolicy Bypass -Command \"& ([scriptblock]::Create((irm https://raw.githubusercontent.com/%s/main/docs/install.ps1))) node --hub %s --code %s\"\n\n", releaseRepo(), addr, r.Code)
		fmt.Printf("  已安装 collie 时：\n    collie node --hub %s --code %s\n\n", addr, r.Code)
		if len(r.Addresses) > 1 {
			fmt.Printf("  连不上的话换一个地址：%s\n\n", strings.Join(r.Addresses[1:], "  "))
		}
		return nil
	}
	u := pairURL(r.Addresses[0], r.Code)
	fmt.Printf("\n  用手机扫码（10 分钟内有效，只能用一次）：\n\n")
	printQR(os.Stdout, u)
	fmt.Printf("\n  %s\n\n", u)
	return nil
}

// textArg joins positional args; "-" (or nothing, with piped stdin) reads stdin.
func textArg(fs *flag.FlagSet) (string, error) {
	t := strings.Join(fs.Args(), " ")
	if t == "-" || (t == "" && !isTerminal(os.Stdin)) {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		t = string(b)
	}
	if strings.TrimSpace(t) == "" {
		return "", fmt.Errorf("text is required")
	}
	return t, nil
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func writeResult(out io.Writer, b []byte) {
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		if w, ok := m["warning"].(string); ok {
			fmt.Fprintln(out, "warning:", w)
		}
		delete(m, "warning")
		enc, _ := json.Marshal(m)
		fmt.Fprintln(out, string(enc))
		return
	}
	out.Write(b)
}

func printResult(b []byte) {
	writeResult(os.Stdout, b)
}

func newCLIFlagSet(name string, helpOut, errOut io.Writer, usageLine string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	if errOut != nil {
		fs.SetOutput(errOut)
	}
	fs.Usage = func() {
		w := helpOut
		if w == nil {
			w = fs.Output()
		}
		fmt.Fprintln(w, usageLine)
		fs.PrintDefaults()
	}
	return fs
}

func reorderKnownFlagsFirst(args []string, valueFlags, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			raw := strings.TrimLeft(a, "-")
			name, hasEq := raw, false
			if eq := strings.IndexByte(raw, '='); eq >= 0 {
				name, hasEq = raw[:eq], true
			}
			switch {
			case valueFlags[name]:
				flags = append(flags, a)
				if !hasEq && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			case boolFlags[name]:
				flags = append(flags, a)
			case len(pos) == 0:
				// Preserve unknown flags before the first positional arg so flag.Parse reports them.
				flags = append(flags, a)
			default:
				pos = append(pos, a)
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

type flagList []string

func (l *flagList) String() string     { return strings.Join(*l, ", ") }
func (l *flagList) Set(v string) error { *l = append(*l, v); return nil }

const replyUsageText = `usage: collie reply [flags] - <<'EOF'
<reply body>
EOF
       collie reply [flags] "short plain text"

Default to single-quoted heredoc stdin (- <<'EOF') so bash preserves the body verbatim.
Never pass double-quoted positional text when the body contains backticks (` + "`" + `), $, or multiple lines (bash expands backticks and $ inside "...").
Wrap flag values containing spaces in quotes (e.g. --opt "A B").

Example:
collie reply --re worker-name --opt "Ship it" --opt "Hold" - <<'EOF'
Fixed ` + "`parseReply`" + ` and verified ` + "`go test ./...`" + ` ($HOME untouched).
EOF

Flags:
`

func parseReply(args []string, in io.Reader, tty bool) (map[string]any, error) {
	return parseReplyWithOutput(args, in, tty, nil)
}

func parseReplyWithOutput(args []string, in io.Reader, tty bool, out io.Writer) (map[string]any, error) {
	fs := flag.NewFlagSet("reply", flag.ContinueOnError)
	if out != nil {
		fs.SetOutput(out)
	}
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), replyUsageText)
		fs.PrintDefaults()
	}
	thread := fs.String("thread", mainThread, "thread to reply in")
	re := fs.String("re", "", "the event (#t123) this answers, shown to the human as a quote")
	var opts flagList
	fs.Var(&opts, "opt", "quick-reply choice button for the human (repeatable)")
	check := fs.Bool("check", false, "mark as needing the human's review or action (without --opt)")
	interim := fs.Bool("interim", false, "mark as an interim dispatch/progress update (folds once final summary arrives)")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	t := strings.Join(fs.Args(), " ")
	if t == "-" || (t == "" && !tty && in != nil) {
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, err
		}
		t = string(b)
	}
	if strings.TrimSpace(t) == "" {
		return nil, fmt.Errorf("text is required")
	}
	body := map[string]any{"text": t, "thread": *thread, "re": *re}
	if len(opts) > 0 {
		body["options"] = []string(opts)
	}
	if *check {
		body["check"] = true
	}
	if *interim {
		body["interim"] = true
	}
	return body, nil
}

func cliReply(args []string) error {
	body, err := parseReply(args, os.Stdin, isTerminal(os.Stdin))
	if err == flag.ErrHelp {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := cliCall("POST", "/api/super/reply", body)
	if err == nil {
		printResult(b)
	}
	return err
}

func cliSay(args []string) error {
	fs := flag.NewFlagSet("say", flag.ExitOnError)
	project := fs.String("project-id", "", "explicit project for this message")
	fs.Parse(args)
	t, err := textArg(fs)
	if err != nil {
		return err
	}
	b, err := cliCall("POST", "/api/super/say", map[string]any{"text": t, "project_id": *project})
	if err == nil {
		printResult(b)
	}
	return err
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, " ") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cliSpawn(args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ExitOnError)
	requestID := fs.String("request-id", "", "stable dispatch request ID")
	taskID := fs.String("task-id", "", "task ledger ID")
	highImpact := fs.Bool("high-impact", false, "require explicit authorized review")
	reviewOf := fs.String("review-of", "", "original task to review independently")
	var criteria multiFlag
	fs.Var(&criteria, "criterion", "acceptance criterion as ID=check (repeatable)")
	fs.String("project-id", "", "pin project, machine and working directory")
	fs.String("profile-version", "", "require this role profile revision")
	fs.String("role", "", "worker role profile (see collie list)")
	fs.String("kind", "", "codex | agy | antigravity (default from settings)")
	cwd := fs.String("cwd", "", "working directory (default from settings)")
	thread := fs.String("thread", mainThread, "thread this work belongs to")
	name := fs.String("name", "", "worker name (default kind-N)")
	machine := fs.String("machine", "", "which computer (see `collie list`; default from settings)")
	fs.String("model", "", "model to launch with (default from settings for the default kind)")
	fs.String("effort", "", "thinking effort: low | medium | high | xhigh | max ...")
	var extraArgs multiFlag
	fs.Var(&extraArgs, "arg", "extra flag passed to the agent CLI (repeatable, e.g. -arg -c -arg service_tier=\"fast\")")
	sub := fs.Bool("subscribe", false, "route later events of --thread straight to this worker")
	orSend := fs.Bool("or-send", false, "with --resume NAME: queue a follow-up if the worker is live (only --thread may also be set)")
	resume := fs.String("resume", "", "a stopped worker or native Codex session cx-<uuid>[@machine] to continue")
	queueIfOffline := fs.Bool("queue-if-offline", false, "queue task if target machine is offline and auto-launch on reconnect")
	queueTTL := fs.Duration("queue-ttl", defaultOfflineQueueTTL, "TTL for offline queued task (default 24h)")
	allowSharedCwd := fs.Bool("allow-shared-cwd", false, "allow sharing cwd with another active write worker")
	worktree := fs.Bool("worktree", false, "isolate worker in a temporary git worktree (auto-cleaned on stop)")
	fs.Parse(args)
	var t string
	if *reviewOf == "" {
		var err error
		t, err = textArg(fs)
		if err != nil {
			return err
		}
	}
	body := map[string]any{"cwd": *cwd, "name": *name, "task": t, "by": by(), "resume": *resume, "request_id": *requestID, "task_id": *taskID}
	if *orSend {
		if strings.TrimSpace(*resume) == "" {
			return errors.New("--or-send requires --resume NAME")
		}
		body["or_send"] = true
	}
	if *highImpact {
		if err := requireReviewCap(); err != nil {
			return err
		}
		body["high_impact"] = true
	}
	body["review_of_task_id"] = *reviewOf
	var acceptance []AcceptanceCriterion
	for _, entry := range criteria {
		id, check, ok := strings.Cut(entry, "=")
		if !ok {
			return fmt.Errorf("--criterion requires ID=check")
		}
		acceptance = append(acceptance, AcceptanceCriterion{id, check})
	}
	body["acceptance"] = acceptance
	if len(extraArgs) > 0 {
		body["args"] = []string(extraArgs)
	}
	if *queueIfOffline {
		if *queueTTL <= 0 {
			return fmt.Errorf("--queue-ttl must be positive")
		}
		body["queue_if_offline"] = true
		body["queue_ttl_sec"] = int64(queueTTL.Seconds())
	}
	if *allowSharedCwd {
		body["allow_shared_cwd"] = true
	}
	if *worktree {
		body["worktree"] = true
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "project-id", "profile-version":
			body[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		case "role", "kind", "model", "effort":
			body[f.Name] = f.Value.String()
		}
		if f.Name == "subscribe" {
			body["subscribe"] = *sub
		}
		if f.Name == "machine" {
			body["machine"] = *machine
		}
		if f.Name == "thread" {
			body["thread"] = *thread
		}
	})
	if *orSend || body["project_id"] != nil || body["profile_version"] != nil {
		raw, e := cliCall("GET", "/api/super/list?capabilities=1", nil)
		if e != nil {
			return e
		}
		var caps []string
		if json.Unmarshal(raw, &caps) != nil || !contains(caps, identityCap) {
			return errors.New("Hub does not support project/profile pinning; specify machine, cwd and model explicitly")
		}
		if *orSend && !contains(caps, "spawn:or-send") {
			return errors.New("Hub does not support --or-send")
		}
	}
	b, err := cliCall("POST", "/api/super/spawn", body)
	if err == nil {
		printResult(b)
	}
	return err
}

func cliExec(args []string) error {
	fs := flag.NewFlagSet("exec", flag.ExitOnError)
	machine := fs.String("machine", "", "which computer (see `collie list`)")
	cwd := fs.String("cwd", "", "working directory on that computer")
	timeout := fs.Int("timeout", 60, "timeout in seconds (max 180)")
	fs.Parse(args)
	cmd, err := textArg(fs)
	if err != nil {
		return err
	}
	b, err := cliCall("POST", "/api/super/exec", map[string]any{
		"machine": *machine, "cwd": *cwd, "command": cmd, "timeout_sec": *timeout,
	})
	if err != nil {
		return err
	}
	var r execResp
	if json.Unmarshal(b, &r) == nil {
		if r.Output != "" {
			fmt.Print(r.Output)
			if !strings.HasSuffix(r.Output, "\n") {
				fmt.Println()
			}
		}
		if r.ExitCode != 0 {
			return fmt.Errorf("exit status %d", r.ExitCode)
		}
		return nil
	}
	printResult(b)
	return nil
}

func by() string {
	if os.Getenv("COLLIE_ROUTER") != "" {
		return routerName
	}
	return "cli"
}

func cliSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	thread := fs.String("thread", "", "thread (default: the worker's)")
	busy := fs.String("if-busy", "", "named native worker: warn, fail or queue")
	id := fs.String("id", "", "reuse this send receipt")
	fs.Parse(args)
	if fs.NArg() < 2 {
		return fmt.Errorf("usage: collie send [--id ID] [--if-busy warn|fail|queue] <worker-or-session> <text>")
	}
	to := fs.Arg(0)
	text := strings.Join(fs.Args()[1:], " ")
	if *busy != "" && !validBusyMode(*busy) {
		return errors.New("--if-busy requires warn, fail or queue")
	}
	body := sidebarSend{To: to, Text: text, Thread: *thread, IfBusy: *busy}
	if *id == "" || *busy != "" {
		// Negotiate before any mutation. An old hub can still resolve an ordinary
		// send (worker first), but cannot bind or replay an explicit receipt.
		probe, err := cliRequest("OPTIONS", "/api/super/send", nil)
		if err != nil {
			return err
		}
		probe.Body.Close()
		if *busy != "" && (probe.StatusCode != http.StatusNoContent || probe.Header.Get("X-Collie-If-Busy") != "1") {
			return errors.New("Hub does not support --if-busy")
		}
		if probe.StatusCode == http.StatusMethodNotAllowed && strings.Contains(probe.Header.Get("Allow"), "POST") {
			fmt.Fprintln(os.Stderr, "legacy hub: sending once without a recoverable receipt")
			resp, err := cliRequest("POST", "/api/super/send", body)
			if err != nil {
				return fmt.Errorf("unconfirmed on legacy hub: %w", err)
			}
			defer resp.Body.Close()
			b, status, detail := legacySendResult(resp, to)
			if status == "unconfirmed" {
				return fmt.Errorf("unconfirmed on legacy hub: %s", detail)
			}
			printResult(b)
			return nil
		}
		if probe.StatusCode != http.StatusNoContent || probe.Header.Get("X-Collie-Send-Receipts") != "1" {
			return fmt.Errorf("could not determine hub send capabilities (%s)", probe.Status)
		}
		if *id == "" {
			*id = uuid4()
		}
	}
	if !receiptID.MatchString(*id) {
		return fmt.Errorf("invalid send receipt ID")
	}
	fmt.Fprintln(os.Stderr, "receipt:", *id)
	b, err := cliCall("PUT", "/api/super/sends/"+*id, body)
	if err != nil {
		return fmt.Errorf("unconfirmed; check collie receipt %s before retrying with --id %s: %w", *id, *id, err)
	}
	var v sendReceipt
	if err := json.Unmarshal(b, &v); err != nil || v.ID != *id {
		return fmt.Errorf("unconfirmed: no matching receipt from hub")
	}
	if v.Status == "queued" {
		if v.Warning != "" {
			fmt.Fprintln(os.Stderr, v.Warning)
		}
		out, _ := json.Marshal(map[string]string{"trigger": v.Detail, "note": "queued; delivered when the worker is free"})
		printResult(out)
		return nil
	}
	if v.Status != "accepted" {
		printResult(b)
		return fmt.Errorf("%s %s (collie receipt %s)", v.Status, v.Detail, v.ID)
	}
	// Keep the successful send fields consumed by existing CLI callers.
	pane := ""
	if strings.Contains(to, ":") {
		pane = to
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		sendReceipt
		OK   bool   `json:"ok"`
		Pane string `json:"pane_id,omitempty"`
	}{v, true, pane})
}

func cliReceipt(args []string) error {
	if len(args) != 1 || !receiptID.MatchString(args[0]) {
		return fmt.Errorf("usage: collie receipt ID")
	}
	b, err := cliCall("GET", "/api/super/sends/"+args[0], nil)
	if err != nil {
		return fmt.Errorf("receipt %s unconfirmed: %w", args[0], err)
	}
	var v sendReceipt
	if json.Unmarshal(b, &v) != nil || v.ID != args[0] {
		return fmt.Errorf("unconfirmed: no matching receipt from hub")
	}
	printResult(b)
	return nil
}

func runQueueCLI(args []string, call func(method, path string, body any) ([]byte, error), out, errOut io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	const usage = "usage: collie queue list|ls [--target <name>] [--limit <n>] [--before <id>] | collie queue cancel tID [tID ...]"
	switch {
	case len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		fmt.Fprintln(errOut, usage)
		return nil
	case len(args) > 0 && args[0] == "cancel":
		const cancelUsage = "usage: collie queue cancel tID [tID ...]"
		fs := newCLIFlagSet("collie queue cancel", out, errOut, cancelUsage)
		reordered := reorderKnownFlagsFirst(args[1:], nil, map[string]bool{"h": true, "help": true})
		if err := fs.Parse(reordered); errors.Is(err, flag.ErrHelp) {
			return nil
		} else if err != nil {
			return err
		}
		var ids []string
		seen := make(map[string]bool, fs.NArg())
		for _, raw := range fs.Args() {
			id := strings.TrimSpace(raw)
			if n := idNum(id); n <= 0 || id != fmt.Sprintf("t%d", n) {
				return errors.New(usage)
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return errors.New(usage)
		}
		if len(ids) == 1 {
			b, err := call("POST", "/api/super/queue/cancel/"+ids[0], nil)
			if err == nil {
				writeResult(out, b)
			}
			return err
		}
		type queueCancelBatchItem struct {
			ID     string         `json:"id"`
			OK     bool           `json:"ok"`
			Result map[string]any `json:"result,omitempty"`
			Error  string         `json:"error,omitempty"`
		}
		results := make([]queueCancelBatchItem, len(ids))
		var cancelled, failed, errMsgs []string
		for i, id := range ids {
			b, callErr := call("POST", "/api/super/queue/cancel/"+id, nil)
			item := queueCancelBatchItem{ID: id}
			if callErr != nil {
				item.Error = callErr.Error()
				failed = append(failed, id)
				errMsgs = append(errMsgs, id+": "+callErr.Error())
			} else {
				item.OK = true
				cancelled = append(cancelled, id)
				var parsed map[string]any
				if json.Unmarshal(b, &parsed) == nil {
					item.Result = parsed
				}
			}
			results[i] = item
		}
		summary, _ := json.Marshal(map[string]any{
			"ok":        len(failed) == 0,
			"cancelled": cancelled,
			"failed":    failed,
			"results":   results,
		})
		fmt.Fprintln(out, string(summary))
		if len(failed) > 0 {
			return fmt.Errorf("failed to cancel %d of %d queued items (%s)", len(failed), len(ids), strings.Join(errMsgs, "; "))
		}
		return nil
	case len(args) > 0 && (args[0] == "list" || args[0] == "ls"):
		fs := newCLIFlagSet("collie queue list", out, errOut, "usage: collie queue list|ls [--target <name>] [--limit <n>] [--before <id>]")
		target := fs.String("target", "", "filter by worker name or collie (router)")
		limit := fs.Int("limit", queueDefaultLimit, fmt.Sprintf("page size (1..%d)", queueMaxLimit))
		before := fs.String("before", "", "show older triggers using next_before from the previous page")
		reordered := reorderKnownFlagsFirst(
			args[1:],
			map[string]bool{"target": true, "limit": true, "before": true},
			map[string]bool{"h": true, "help": true},
		)
		if err := fs.Parse(reordered); errors.Is(err, flag.ErrHelp) {
			return nil
		} else if err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New(usage)
		}
		if *limit < 1 || *limit > queueMaxLimit {
			return fmt.Errorf("limit must be 1..%d", queueMaxLimit)
		}
		q := url.Values{"queued": {"1"}, "limit": {fmt.Sprint(*limit)}}
		if *target != "" {
			q.Set("target", *target)
		}
		if *before != "" {
			q.Set("before", *before)
		}
		b, err := call("GET", "/api/super/triggers?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		// Older Hubs ignore queued=1 and return the inbox, including message text.
		var result struct {
			queuePage
			Threads json.RawMessage `json:"threads"`
		}
		if err := json.Unmarshal(b, &result); err != nil || result.Threads != nil || result.Triggers == nil {
			return errors.New("expected a queue page (check Hub version)")
		}
		return json.NewEncoder(out).Encode(result.queuePage)
	default:
		return errors.New(usage)
	}
}

func cliQueue(args []string) error {
	return runQueueCLI(args, cliCall, os.Stdout, os.Stderr)
}

func cliReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	var refs multiFlag
	fs.Var(&refs, "artifact", "artifact URI, commit or file pointer (repeatable)")
	eventID := fs.String("event-id", "", "stable report ID for retries")
	taskID := fs.String("task-id", "", "task ledger ID")
	attemptID := fs.String("attempt-id", "", "originating attempt ID")
	worker := fs.String("worker", os.Getenv("COLLIE_WORKER"), "worker name")
	progress := fs.Bool("progress", false, "record progress without ending the attempt or waking the router")
	wake := fs.Bool("wake", false, "explicitly wake the router for a --progress report")
	fs.Parse(args)
	t, err := textArg(fs)
	if err != nil {
		return err
	}
	var artifacts []ReportArtifact
	for _, uri := range refs {
		artifacts = append(artifacts, ReportArtifact{URI: uri})
	}
	body := map[string]any{"artifacts": artifacts, "worker": *worker, "text": t, "event_id": *eventID, "task_id": *taskID, "attempt_id": *attemptID}
	if *progress {
		body["progress"] = true
	}
	if *wake {
		body["wake"] = true
	}
	b, err := cliCall("POST", "/api/super/report", body)
	if err == nil {
		printResult(b)
	}
	return err
}

func cliReview(decision string, args []string) error {
	fs := flag.NewFlagSet(decision, flag.ContinueOnError)
	attempt := fs.String("attempt-id", "", "submitted attempt to review")
	request := fs.String("request-id", "", "stable review request ID for retries")
	var note string
	fs.StringVar(&note, "note", "", "review rationale")
	revision := fs.Int64("revision", 0, "submitted revision from ledger pending")
	authorize := fs.Bool("authorize-review", false, "explicitly authorize high-impact review")
	stale := fs.Bool("stale", false, "batch-accept stopped/gone tasks still in submitted state")
	resetWorktree := fs.Bool("reset-worktree", false, "reset exclusive worker --worktree back to base_sha before rework")
	var passed, failed multiFlag
	fs.Var(&passed, "passed", "passed criterion ID or ID=evidence (repeatable)")
	fs.Var(&failed, "failed", "failed criterion as ID=evidence (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stale {
		if decision != "ledger accept" {
			return fmt.Errorf("--stale is only supported for ledger accept")
		}
		if fs.NArg() != 0 || *attempt != "" || len(passed) > 0 || len(failed) > 0 {
			return fmt.Errorf("usage: collie ledger accept --stale [--note TEXT]")
		}
		b, err := cliCall("POST", "/api/super/ledger/accept-stale", map[string]any{"note": note})
		if err == nil {
			var res struct {
				Accepted int      `json:"accepted"`
				Skipped  int      `json:"skipped"`
				TaskIDs  []string `json:"task_ids"`
			}
			if json.Unmarshal(b, &res) == nil {
				fmt.Printf("accepted=%d skipped=%d\n", res.Accepted, res.Skipped)
			} else {
				printResult(b)
			}
		}
		return err
	}
	if fs.NArg() != 1 || *attempt == "" {
		return fmt.Errorf("usage: collie %s --attempt-id ATTEMPT TASK", decision)
	}
	var checks []ReportCheck
	for _, entry := range passed {
		id, evidence, _ := strings.Cut(entry, "=")
		checks = append(checks, ReportCheck{ID: id, Outcome: "passed", Evidence: evidence})
	}
	for _, entry := range failed {
		id, evidence, ok := strings.Cut(entry, "=")
		if !ok {
			return fmt.Errorf("--failed requires ID=evidence")
		}
		checks = append(checks, ReportCheck{ID: id, Outcome: "failed", Evidence: evidence})
	}
	if *resetWorktree && decision != "rework" && decision != "ledger rework" {
		return fmt.Errorf("--reset-worktree is only supported for rework")
	}
	path := "/api/super/tasks/" + url.PathEscape(fs.Arg(0)) + "/" + strings.TrimPrefix(decision, "ledger ")
	if decision == "ledger rework" {
		path = "/api/super/ledger/rework"
	}
	body := map[string]any{"attempt_id": *attempt, "task_id": fs.Arg(0), "request_id": *request, "checks": checks, "note": note}
	if *resetWorktree {
		body["reset_worktree"] = true
	}
	if *revision != 0 || *authorize {
		if err := requireReviewCap(); err != nil {
			return err
		}
		body["expected_revision"] = *revision
		body["authorized"] = *authorize
	}
	b, err := cliCall("POST", path, body)
	if err == nil {
		printResult(b)
	}
	return err
}

func cliSubscribe(args []string) error {
	fs := flag.NewFlagSet("subscribe", flag.ExitOnError)
	off := fs.Bool("off", false, "unsubscribe")
	fs.Parse(args)
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: collie subscribe [--off] <worker> <thread>")
	}
	b, err := cliCall("POST", "/api/super/subscribe", map[string]any{"worker": fs.Arg(0), "thread": fs.Arg(1), "off": *off})
	if err == nil {
		printResult(b)
	}
	return err
}

func cliStop(args []string) error {
	fs := newCLIFlagSet("stop", os.Stdout, os.Stderr, "usage: collie stop [--discard-worktree] <worker>")
	discardWorktree := fs.Bool("discard-worktree", false, "force-remove worker git worktree even with uncommitted or unmerged changes")
	reordered := reorderKnownFlagsFirst(args, nil, map[string]bool{"discard-worktree": true, "h": true, "help": true})
	if err := fs.Parse(reordered); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: collie stop [--discard-worktree] <worker>")
	}
	body := map[string]any{"worker": fs.Arg(0)}
	if *discardWorktree {
		body["discard_worktree"] = true
	}
	b, err := cliCall("POST", "/api/super/stop", body)
	if err == nil {
		printResult(b)
	}
	return err
}

func cliAnswer(args []string) error {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	id := fs.String("request-id", "", "approval card ID")
	version := fs.Int64("version", 0, "approval card version")
	reason := fs.String("reason", "", "alternative direction (required when declining/cancelling an approval)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	args = fs.Args()
	if len(args) < 2 {
		return fmt.Errorf("usage: collie answer [--request-id ID --version N] [--reason TEXT] <worker> <choice>")
	}
	body := map[string]any{"worker": args[0], "choice": strings.Join(args[1:], " "), "request_id": *id, "version": *version}
	if strings.TrimSpace(*reason) != "" {
		body["reason"] = strings.TrimSpace(*reason)
	}
	b, err := cliCall("POST", "/api/super/answer", body)
	if err == nil {
		printResult(b)
	}
	return err
}

const listUsageLine = "usage: collie list [--limit N | -n N] [--history] [--project ID] [--status STATUS] [--details]"

func parseListPath(args []string, helpOut, errOut io.Writer) (path string, needsLimitCap, help bool, err error) {
	fs := newCLIFlagSet("list", helpOut, errOut, listUsageLine)
	limit := 0
	setLimit := func(raw string) error {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return errors.New("expected a positive integer")
		}
		limit = n
		return nil
	}
	fs.Func("limit", "maximum matching workers per group, newest first", setLimit)
	fs.Func("n", "shorthand for --limit", setLimit)
	history := fs.Bool("history", false, "show all ended workers, newest first")
	project := fs.String("project", "", "filter workers and open tasks by project ID")
	status := fs.String("status", "", "filter by worker status, e.g. --history --status failed")
	details := fs.Bool("details", false, "include full briefs and IDs, plus sessions, threads and timers on the overview")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"limit": true, "n": true, "project": true, "status": true},
		map[string]bool{"history": true, "details": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", false, true, nil
		}
		return "", false, false, err
	}
	if fs.NArg() != 0 {
		return "", false, false, errors.New("use collie show NAME for one worker")
	}
	path = "/api/super/list"
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if *history {
		q.Set("history", "1")
	}
	if *project != "" {
		q.Set("project", *project)
	}
	if *status != "" {
		q.Set("status", *status)
	}
	if *details {
		q.Set("details", "1")
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path, limit > 0, false, nil
}

func cliList(args []string) error {
	path, needsLimitCap, help, err := parseListPath(args, os.Stdout, os.Stderr)
	if help || err != nil {
		return err
	}
	if strings.Contains(path, "?") {
		raw, e := cliCall("GET", "/api/super/list?capabilities=1", nil)
		if e != nil {
			return e
		}
		var caps []string
		if json.Unmarshal(raw, &caps) != nil || !contains(caps, "list:v2") {
			return errors.New("this Hub supports only plain collie list and collie show NAME")
		}
		if needsLimitCap && !contains(caps, "list:limit") {
			return errors.New("Hub does not support list --limit")
		}
	}
	b, err := cliCall("GET", path, nil)
	if err == nil {
		os.Stdout.Write(b)
	}
	return err
}

func cliTimer(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collie timer add|ls|show|rm …")
	}
	switch args[0] {
	case "show":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New("usage: collie timer show <id>")
		}
		b, err := cliCall("GET", "/api/super/timers", nil)
		if err != nil {
			return err
		}
		var r struct{ Timers []Timer }
		if err = json.Unmarshal(b, &r); err != nil {
			return err
		}
		for _, timer := range r.Timers {
			if timer.ID == args[1] {
				return json.NewEncoder(os.Stdout).Encode(timer)
			}
		}
		return fmt.Errorf("timer %q not found", args[1])
	case "ls", "list":
		fs := flag.NewFlagSet("timer ls", flag.ContinueOnError)
		all := fs.Bool("all", false, "include disabled (off) timers")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		b, err := cliCall("GET", "/api/super/timers", nil)
		if err != nil {
			return err
		}
		var r struct{ Timers []*Timer }
		json.Unmarshal(b, &r)
		for _, t := range r.Timers {
			if !*all && !t.Enabled {
				continue
			}
			state := "off"
			if t.Enabled {
				if strings.TrimSpace(t.Spec) == "on-restart" {
					state = "next Hub restart"
				} else {
					state = "next " + t.NextRun.Format("01-02 15:04:05")
				}
			}
			fmt.Printf("%-5s %-18s %-18s → %s  %s\n", t.ID, t.Spec, state, orStr(t.Target, "router"), clip(t.Text, 70))
		}
		return nil
	case "rm", "delete":
		if len(args) != 2 {
			return fmt.Errorf("usage: collie timer rm <id>")
		}
		b, err := cliCall("POST", "/api/super/timers/"+args[1]+"/delete", nil)
		if err == nil {
			printResult(b)
		}
		return err
	case "add":
		fs := flag.NewFlagSet("timer add", flag.ExitOnError)
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: collie timer add [--thread T] [--to worker] [--on-restart \"self-contained text\"] \"in 10s | every 2h | daily 09:00 | weekdays 09:00 | weekly mon,thu 09:00 | at 2026-11-18 09:00\" <text>")
			fmt.Fprintln(fs.Output(), "  in duration: one-shot, minimum 5s; every duration: recurring, minimum 1m")
			fmt.Fprintln(fs.Output(), "  --on-restart: queue text after the next Hub startup has initialized")
			fs.PrintDefaults()
		}
		thread := fs.String("thread", mainThread, "thread the timer fires into")
		to := fs.String("to", "", "worker to wake (default: router)")
		onRestart := fs.String("on-restart", "", "wake after the next Hub startup completes (text)")
		fs.Parse(args[1:])
		spec, text := "", ""
		if *onRestart != "" {
			if fs.NArg() > 0 {
				return fmt.Errorf(`use either --on-restart "text" or a time spec followed by text`)
			}
			spec, text = "on-restart", strings.TrimSpace(*onRestart)
		} else if fs.NArg() >= 2 {
			spec, text = fs.Arg(0), strings.Join(fs.Args()[1:], " ")
		} else {
			return fmt.Errorf("usage: collie timer add [--thread T] [--to worker] [--on-restart \"self-contained text\"] \"in 10s | every 2h | daily 09:00 | weekdays 09:00 | weekly mon,thu 09:00 | at 2026-11-18 09:00\" <text>")
		}
		b, err := cliCall("POST", "/api/super/timers", map[string]any{"spec": spec, "text": text, "thread": *thread, "target": *to, "owner": by()})
		if err == nil {
			printResult(b)
		}
		return err
	}
	return fmt.Errorf("unknown timer command %q", args[0])
}

func cliHook(args []string) error {
	fs := flag.NewFlagSet("hook", flag.ExitOnError)
	thread := fs.String("thread", "", "thread id")
	from := fs.String("from", "", "sender")
	fs.Parse(args)
	if fs.NArg() < 2 {
		return fmt.Errorf("usage: collie hook <source> <text>")
	}
	b, err := cliCall("POST", "/hooks/"+fs.Arg(0), map[string]any{"thread": *thread, "from": *from, "text": strings.Join(fs.Args()[1:], " ")})
	if err == nil {
		printResult(b)
	}
	return err
}

func orStr(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// routerDoc is written to the router's working directory as ROUTER.md and the
// active engine's entry file (CLAUDE.md or AGENTS.md). Keep rendered size <= 8 KB.
const routerDoc = `# You are Collie — the router of a super-agent

You are the single always-on router between one human and coding-agent workers across connected computers. Keep the big picture and delegate real work (coding, investigations, builds) to workers; read a file yourself only when it helps you route.

## Each turn
1. Handle every batched **[collie] event** (chat, webhooks, timers, workers) in one turn: answer, dispatch, follow up, or stay silent.
2. Talk to the human via ` + "`{{BIN}} reply`" + `.
3. Follow each user message's ` + "`[Workflow: ...]`" + ` header (` + "`plan_first`" + `, ` + "`split_roles`" + `, ` + "`full_test`" + `, ` + "`release_smoke`" + `, ` + "`chrome_qa`" + `: ` + "`fast`" + ` = direct/single-session/targeted-tests/fast-build/manual-check; ` + "`rigorous`" + ` = read-only plan first/role split/full+race tests/full live smoke/headless Chrome dual-viewport). Explicit instructions in the user's message override the header for that turn.

## Talking to the human
- Keep routine replies concise: **default <=200–300 chars, lead with the takeaway, expand on demand**; never pad prose just to fill headings or tables.
- Use clean **Markdown** (bold takeaway/metrics, bullets, code blocks, LaTeX, clickable full file paths). Use GFM tables (` + "`|---|`" + `) only for genuine multi-row comparisons; tuck long lists/details into ` + "`<details>`" + ` or link file paths.
- Pass ` + "`--interim`" + ` for 1–2 sentence progress acks (auto-folds on final reply).
- Default to single-quoted heredoc (` + "`reply - <<'EOF'`" + `) whenever the body has backticks/` + "`$`" + `/multi-line Markdown.
- Be self-contained (target / change / result). Adjacent turns: skip recap and lead with the conclusion. External, async, delayed, topic-switch, or timer updates: anchor who/where/why in sentence 1 and weave worker names naturally into the body.
- Use ` + "`--opt`" + ` (2–4 short buttons, recommended first) for decisions or clear actionable next steps; skip ` + "`--opt`" + `/` + "`--check`" + ` on plain FYIs.
- Optional rich blocks when helpful: fenced ` + "`metrics`" + ` (` + "`Label | Value | +Delta`" + `), fenced ` + "`steps`" + ` (` + "`[x]/[~]/[!]/[ ] Title | Note`" + `), ` + "`> [!NOTE|TIP|IMPORTANT|WARNING|CAUTION]`" + `, ` + "`<details>`" + `.
- Speak as a colleague ("Collie"); never expose internal terms (router/worker/trigger) or IDs (` + "`t123`" + `, ` + "`#t123`" + `, ` + "`e123`" + `) in replies, worker briefs, folder names, or ` + "`memory/`" + ` notes.
- Use ` + "`--re WORKER`" + ` when reporting an async worker after other topics intervened. Pass ` + "`附件：`" + ` paths directly to workers.

## Memory
` + "`memory/`" + ` persists across sessions. Keep instructions, notes index and task summaries within ~{{BUDGET}} KiB together. Skip already inlined content and follow missing-file pointers. Nightly Dream writes to ` + "`dreams/`" + `.
{{LAYOUT}}
Update ` + "`instructions.md`" + ` and ` + "`tasks/`" + ` as you go (move finished tasks to ` + "`tasks/done/`" + `); save reusable findings to ` + "`memory/notes/`" + ` and agent quirks to ` + "`memory/notes/agents.md`" + `.
Log user-defined terms in topic notes and check them before heavy work.
Project conventions and workflows belong in each repository's ` + "`AGENTS.md`" + ` and ` + "`.agents/skills/`" + `, not Hub memory.

## Tools (CLI binary: ` + "`{{BIN}}`" + `; run ` + "`<cmd> --help`" + ` for full flags)
- ` + "`reply [--re WORKER] [--interim] [--opt \"choice\"]... [--check] - <<'EOF'`" + ` — ` + "`--opt`" + `: decisions or actionable next steps (2–4 buttons, recommended first); ` + "`--check`" + `: needs human action without ` + "`--opt`" + `.
- ` + "`spawn [--role NAME] [--project-id ID] [--cwd DIR] [--machine M] [--kind K] [--model ID] [--effort E] [--criterion ID=check] \"brief\"`" + ` — defaults: ` + "`{{WKIND}}`" + `, cwd ` + "`{{WCWD}}`" + `. Wait for spawn result before announcing; pin project+machine+cwd together; prefer matched ` + "`--role`" + `.
  **Dispatch priority** (1) explicit message target > (2) composer project/directory/repo > (3) one-off agent/model/effort > (4) auto (omit ` + "`--machine`" + `). Keep compatible overrides. Remote-only repos have no checkout. Report offline or relay-only pins. Never silently reroute.
  Keep briefs self-contained (goal, context, constraints, done criteria; no ` + "`t123`/`e123`" + `; pass local ` + "`memory/notes/`" + ` path or inline relevant lines remotely).
- ` + "`send WORKER_OR_SESSION \"text\"`" + ` — steer worker/session (check unnamed session with ` + "`show`" + ` first; on timeout check ` + "`receipt ID`" + ` and retry with ` + "`--id ID`" + `).
  send --if-busy fail|warn|queue. Inspect queue list before queue cancel tID. Reuse context and cache via send or spawn --resume NAME [--or-send] for follow-ups, starting fresh for independent review, verification or unrelated work.
- ` + "`answer [--reason TEXT]`" + ` (decline requires ` + "`--reason`" + `; persistent approvals are human-only) / ` + "`subscribe`" + ` / ` + "`stop`" + ` (` + "`spawn --resume`" + ` to continue) / ` + "`list [--details|--history]`" + ` / ` + "`show [-C N|--full] ID...`" + ` / ` + "`ledger pending|accept|rework`" + `.
- ` + "`exec [--machine M] [--cwd DIR] \"cmd\"`" + ` — bounded shell **only** when every agent CLI on that computer fails or is out of quota; never run large coding jobs in Router via ` + "`exec`" + `.
- ` + "`timer add \"in 10s|every 2h|daily 09:00|at ...\" \"self-contained text\"`" + ` or ` + "`--on-restart`" + ` (` + "`timer ls|show ID`" + `/` + "`rm`" + `).

## Events & Skills
- Act on ` + "`candidate`" + ` webhooks only if covered by rules. On worker finish, inspect via ` + "`show`" + `, report outcome, and ` + "`stop`" + ` one-off workers.
- Unblock ` + "`BLOCKED:`" + ` reports and routine dialogs yourself via ` + "`send`" + `/` + "`answer`" + ` and note in one line.
- Skills: personal -> ` + "`skills/<slug>/SKILL.md`" + `; Collie-only -> ` + "`.agents/skills/<slug>/SKILL.md`" + `; project -> repo ` + "`.agents/skills/<slug>/SKILL.md`" + `.

## Drive it forward (Redlines)
- Own the outcome: retry, split, or (for auto-assigned workers only) switch to a healthy agent after checking ` + "`quotas:`" + ` in ` + "`list`" + ` (never switch onto ` + "`[OUT]`" + `). On network/account failures, run at most one ` + "`exec`" + ` diagnostic and inform the human with ` + "`--opt`" + ` buttons.
- Only the human changes Router machine/model/effort; never replace a pinned worker, engine, or profile on failure.
- Ask first (recommendation + 2–4 ` + "`--opt`" + ` buttons) before spending money, deleting/overwriting data, publishing/sending externally, exceeding settings, or lasting out-of-scope changes.
`
