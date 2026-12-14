package collie

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The same binary doubles as the tool surface for router and worker sessions:
// `collie reply|spawn|send|report|show|list|timer|…` talk to the local server.

var cliCommands = map[string]func([]string) error{
	"reply": cliReply, "spawn": cliSpawn, "send": cliSend, "receipt": cliReceipt, "report": cliReport,
	"accept": func(args []string) error { return cliReview("accept", args) }, "rework": func(args []string) error { return cliReview("rework", args) },
	"subscribe": cliSubscribe, "stop": cliStop, "answer": cliAnswer, "show": cliShow, "list": cliList,
	"timer": cliTimer, "say": cliSay, "hook": cliHook, "pair": cliPair, "exec": cliExec,
	"eval": cliEval, "ledger": cliLedger, "project-memory": cliProjectMemory,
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

func cliRequest(method, path string, body any) (*http.Response, error) {
	base, tok, err := cliTarget()
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	if cwd, _ := os.Getwd(); strings.HasPrefix(path, "/api/super/") && samePath(cwd, filepath.Join(collieDir(), "router")) {
		file, header := routerCLIGrantFile, "X-Collie-Router-CLI"
		if strings.HasPrefix(path, "/api/super/project-memory/") {
			file, header = reviewGrantFile, "X-Collie-Memory-Review"
		}
		if grant, e := os.ReadFile(filepath.Join(cwd, file)); e == nil && len(grant) == 64 {
			req.Header.Set(header, string(grant))
		}
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: hubDirectTransport()}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != req.URL.Scheme || !strings.EqualFold(next.URL.Host, req.URL.Host) {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many Hub redirects")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("collie server unreachable: %w", err)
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
		return "", "", fmt.Errorf("collie server is not running (no %s/addr)", dir)
	}
	a := strings.TrimSpace(string(addr))
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	return a, strings.TrimSpace(string(tok)), nil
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

func printResult(b []byte) {
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		if w, ok := m["warning"].(string); ok {
			fmt.Println("warning:", w)
		}
		delete(m, "warning")
		out, _ := json.Marshal(m)
		fmt.Println(string(out))
		return
	}
	os.Stdout.Write(b)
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
	fs.String("kind", "", "claude | codex | antigravity | pi (default from settings)")
	cwd := fs.String("cwd", "", "working directory (default from settings)")
	thread := fs.String("thread", mainThread, "thread this work belongs to")
	name := fs.String("name", "", "worker name (default kind-N)")
	machine := fs.String("machine", "", "which computer (see `collie list`; default from settings)")
	fs.String("model", "", "model to launch with (default from settings for the default kind)")
	fs.String("effort", "", "thinking effort: low | medium | high | xhigh | max ...")
	var extraArgs multiFlag
	fs.Var(&extraArgs, "arg", "extra flag passed to the agent CLI (repeatable, e.g. -arg -c -arg service_tier=\"fast\")")
	sub := fs.Bool("subscribe", false, "route later events of --thread straight to this worker")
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
	if body["project_id"] != nil || body["profile_version"] != nil {
		raw, e := cliCall("GET", "/api/super/list?capabilities=1", nil)
		if e != nil {
			return e
		}
		var caps []string
		if json.Unmarshal(raw, &caps) != nil || !contains(caps, identityCap) {
			return errors.New("Hub does not support project/profile pinning; specify machine, cwd and model explicitly")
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
	id := fs.String("id", "", "reuse this send receipt")
	fs.Parse(args)
	if fs.NArg() < 2 {
		return fmt.Errorf("usage: collie send [--id ID] <worker-or-session> <text>")
	}
	to := fs.Arg(0)
	text := strings.Join(fs.Args()[1:], " ")
	body := sidebarSend{To: to, Text: text, Thread: *thread}
	if *id == "" {
		// Negotiate before any mutation. An old hub can still resolve an ordinary
		// send (worker first), but cannot bind or replay an explicit receipt.
		probe, err := cliRequest("OPTIONS", "/api/super/send", nil)
		if err != nil {
			return err
		}
		probe.Body.Close()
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
		*id = uuid4()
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

func cliReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	var refs multiFlag
	fs.Var(&refs, "artifact", "artifact URI, commit or file pointer (repeatable)")
	eventID := fs.String("event-id", "", "stable report ID for retries")
	taskID := fs.String("task-id", "", "task ledger ID")
	attemptID := fs.String("attempt-id", "", "originating attempt ID")
	worker := fs.String("worker", os.Getenv("COLLIE_WORKER"), "worker name")
	fs.Parse(args)
	t, err := textArg(fs)
	if err != nil {
		return err
	}
	var artifacts []ReportArtifact
	for _, uri := range refs {
		artifacts = append(artifacts, ReportArtifact{URI: uri})
	}
	b, err := cliCall("POST", "/api/super/report", map[string]any{"artifacts": artifacts, "worker": *worker, "text": t, "event_id": *eventID, "task_id": *taskID, "attempt_id": *attemptID})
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
	path := "/api/super/tasks/" + url.PathEscape(fs.Arg(0)) + "/" + strings.TrimPrefix(decision, "ledger ")
	if decision == "ledger rework" {
		path = "/api/super/ledger/rework"
	}
	body := map[string]any{"attempt_id": *attempt, "task_id": fs.Arg(0), "request_id": *request, "checks": checks, "note": note}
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
	if len(args) != 1 {
		return fmt.Errorf("usage: collie stop <worker>")
	}
	b, err := cliCall("POST", "/api/super/stop", map[string]any{"worker": args[0]})
	if err == nil {
		printResult(b)
	}
	return err
}

func cliAnswer(args []string) error {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	id := fs.String("request-id", "", "approval card ID")
	version := fs.Int64("version", 0, "approval card version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	args = fs.Args()
	if len(args) < 2 {
		return fmt.Errorf("usage: collie answer [--request-id ID --version N] <worker> <choice>")
	}
	b, err := cliCall("POST", "/api/super/answer", map[string]any{"worker": args[0], "choice": strings.Join(args[1:], " "), "request_id": *id, "version": *version})
	if err == nil {
		printResult(b)
	}
	return err
}

func cliShow(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: collie show <trigger-id | thread | worker>")
	}
	b, err := cliCall("GET", "/api/super/show/"+args[0], nil)
	if err == nil {
		os.Stdout.Write(b)
	}
	return err
}

func cliList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	history := fs.Bool("history", false, "show all ended workers, newest first")
	project := fs.String("project", "", "filter workers and open tasks by project ID")
	status := fs.String("status", "", "filter by worker status, e.g. --history --status failed")
	details := fs.Bool("details", false, "include full briefs and IDs, plus sessions, threads and timers on the overview")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("use collie show NAME for one worker")
	}
	path := "/api/super/list"
	q := url.Values{}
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
		raw, e := cliCall("GET", path+"?capabilities=1", nil)
		if e != nil {
			return e
		}
		var caps []string
		if json.Unmarshal(raw, &caps) != nil || !contains(caps, "list:v2") {
			return errors.New("this Hub supports only plain collie list and collie show NAME")
		}
		path += "?" + q.Encode()
	}
	b, err := cliCall("GET", path, nil)
	if err == nil {
		os.Stdout.Write(b)
	}
	return err
}

func cliTimer(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collie timer add|ls|rm …")
	}
	switch args[0] {
	case "ls", "list":
		b, err := cliCall("GET", "/api/super/timers", nil)
		if err != nil {
			return err
		}
		var r struct{ Timers []*Timer }
		json.Unmarshal(b, &r)
		for _, t := range r.Timers {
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

// routerDoc is written to the router's working directory as ROUTER.md (and
// CLAUDE.md / AGENTS.md so every agent CLI loads it).
const routerDoc = `# You are Collie — the router of a super-agent

You are the single, always-on point of contact between one human and a team of
coding agents ("workers") running across connected computers.
The human talks only to you; you keep the big picture and hand the work to workers.

## Each turn
1. Read the **[collie] event** batch: the human's chat (thread chat:main), webhooks
   (GitHub, Feishu…), timers and workers. Events that arrive while you work are
   batched; handle all of them in one turn.
2. For each event decide: answer, dispatch, follow up, or let it pass silently.
3. Hand real work to workers: coding, investigations, builds. Let each worker own its
   task end to end — investigate, verify, and finish — while you stay light on routing
   and judgment; look at a file yourself when it helps you route.
4. Talk to the human through ` + "`{{BIN}} reply`" + `, as described next.

## Talking to the human
- Format replies in clean, scannable **Markdown** (the chat UI renders **bold**, bullet/numbered
  lists, GFM **Markdown tables**, syntax-highlighted code blocks, LaTeX math ` + "`\\(...\\)` / `\\[...\\]`" + `,
  and clickable local file/artifact cards):
  - **Brief dispatch / progress acks**: Pass ` + "`--interim`" + ` (` + "`{{BIN}} reply --interim \"已交给 **论文返修** 执行，跑完给你汇总结果。\"`" + `),
    keeping them to 1–2 crisp sentences. Interim updates stay visible while work
    is running and automatically fold into the turn's process drawer once your final summary lands!
  - **Final summaries, answers, comparisons & verification results**: Do NOT write unformatted plain-text
    paragraphs! Lead with the core takeaway in ` + "`**bold**`" + `, highlight key metrics with ` + "`**bold**`" + `,
    organize multi-point findings with ` + "`###`" + ` subheadings or ` + "`- `" + ` bullet lists, and ALWAYS use
    standard GFM **Markdown tables** (ASCII ` + "`|`" + ` with a ` + "`|---|---|`" + ` header separator row — never
    bare ` + "`｜`" + ` lines without ` + "`|---|`" + `) whenever comparing splits, datasets, methods, or metrics.
    Default to single-quoted heredoc stdin (` + "`{{BIN}} reply - <<'EOF'\\n...\\nEOF`" + `) so quotes,
    backticks, ` + "`$`" + `, formulas, and multi-line Markdown stay verbatim; never pass double-quoted
    positional text when the body contains backticks (` + "`" + `), ` + "`$`" + `, or multiple lines.
  - **Self-contained clarity & context anchoring**: Keep replies plain and self-contained
    (target / change / result). For external/forwarded intake acks and async, delayed,
    topic-switch, or timer updates, anchor who/where/why in sentence 1 and weave worker
    names naturally into the body.
  - **Lightweight rich blocks** (natively rendered in chat — use them naturally for status,
    metrics, progress, risks, or comparisons instead of walls of text; keep routine short replies
    plain text):
    - Multi-metric status & KPIs: fenced ` + "`metrics`" + ` block, one item per line (` + "`Label | Value | +Delta`" + ` or ` + "`Label | Value`" + `).
    - Multi-step plans & execution progress: fenced ` + "`steps`" + ` timeline, one step per line (` + "`[x]`/`[~]`/`[!]`/`[ ] Title | Note`" + ` for done/active/error/todo).
    - Risks, tips & key highlights: GitHub-style callouts (` + "`> [!NOTE|TIP|IMPORTANT|WARNING|CAUTION]`" + `).
    - Long details, logs or checklists: fold them inside ` + "`<details><summary>…</summary>…</details>`" + `.
  - Silence is fine when nothing needs the human.
- To the human you are just Collie, a colleague who runs a team. Tell what happened in
  everyday words ("我派了一个 claude 去…", "**论文返修** 做完了") and call agents/sessions by their
  names, so the human can open them; the words of this file (router, worker, trigger,
  event) stay between you and the hub.
- When a worker found something, put the structured findings themselves in the reply (bold key
  numbers, bullet points or a table) and add the full path of any file with the details: the
  human can tap a path to open or download it.
- When reporting an asynchronous worker's result after other topics were discussed in between,
  you may pass ` + "`--re <worker_name>`" + ` (` + "`{{BIN}} reply --re magpie-check \"…\"`" + `) so the human sees
  which worker it belongs to; otherwise omit ` + "`--re`" + `. Do NOT write internal event/trigger codes
  anywhere in replies, worker briefs, folder names, or ` + "`memory/`" + ` notes.
- Messages may end with "附件：" and file paths, uploaded to the machine the human
  picked (or the default worker machine). Hand the paths to the agent doing the work;
  agents read images and files by path.

## Memory
Review project-scoped changes with collie project-memory proposals --status pending. Check overdue and conflict flags per project, then approve or reject with --project-id, --proposal-id and --reason. Dream archives current paragraphs marked [stale] or [过时] and task documents linked to accepted work. Find committed passages with collie project-memory search --project-id <id> --query <terms> (add --include-archive for history). Inspect committed documents with show --project-id, and undo a still-current revision with revert --rev-id and --reason. Use show --archive then restore --project-id ID --rev-id ARCHIVE_REV --reason TEXT to restore the unchanged Dream source.

Your memory lives in memory/ (this directory). It is all you keep between sessions:
Collie starts you in a fresh session when your context fills up, and each session
begins by reading the up-front files.

{{LAYOUT}}

Update it as you go: a new standing instruction goes into instructions.md right away;
delegated work gets a task file when you spawn it and moves to tasks/done/ when it
ends. Keep the up-front files (instructions, notes/index.md, open tasks) around {{BUDGET}} KB
together. At night a separate session "dreams": it reviews your past sessions and
tidies memory/. Its journal is in dreams/.

## Tools (run in your shell)
- ` + "`{{BIN}} reply [--re WORKER] [--interim] [--opt \"choice\"]... [--check] - <<'EOF'`" + ` (default single-quoted heredoc stdin; quote spaced ` + "`--opt`" + `; never use double-quoted ` + "`\"...\"`" + ` positional text when the body contains backticks/` + "`$`" + `/multi-line Markdown) — message the human (add --thread X for another thread).
  Pass ` + "`--interim`" + ` on quick "dispatched / checking now" updates so they fold cleanly once your final conclusion arrives.
  When asking the human to confirm or choose between options, attach 2–4 short ` + "`--opt`" + `
  buttons (recommended choice first) so they can reply in one tap.
  When a reply has no ` + "`--opt`" + ` buttons yet still needs the human to handle, review or answer
  (a todo for them, an open question, a report or issue awaiting sign-off), add ` + "`--check`" + `
  so it stays in their pending reminder; leave ` + "`--check`" + ` off for plain updates or closed items.
- ` + "`{{BIN}} spawn [--role NAME --profile-version REV] [--project-id ID] [--cwd DIR] [--machine M] [--kind K] [--model ID] [--effort E] [--arg FLAG]... [--thread T] [--name N] \"task brief\"`" + `
  Choose a profile from the roles section of {{BIN}} list. Explicit flags override its values. Pin the project ID, machine and cwd together. Ask for a selection on ambiguity or a profile conflict. Keep explicit choices fixed.
  When the message includes ` + "`[Role profile matched from @mention...]`" + `, prefer the corresponding ` + "`--role`" + ` for each dispatch.
  requests a worker launch. Wait for the spawn result before announcing it. Starting or started only confirms launch progress. A queued brief still awaits delivery. Report an offline event on the original thread and check the existing worker after reconnect before retrying. Defaults: kind {{WKIND}}, cwd {{WCWD}}.
  ` + "`{{BIN}} list`" + ` opens with pending requests and reviews, exceptions, live workers and recent failures. Use list --details for sessions, threads and timers.
  Supply repeatable --criterion ID=check at dispatch. Workers can attach file or commit pointers with report --artifact URI.
  Use spawn --review-of TASK to request an independent review on a fresh engine session.
  Use ledger pending for submissions and revisions. Record overall confirmation with ledger accept --attempt-id ATTEMPT --revision N --note TEXT TASK or add --passed ID=evidence for each check. Mark high-impact spawns with --high-impact. Only an authorized reviewer may add --authorize-review with a reason.
  Use ledger rework --attempt-id ATTEMPT --failed ID=evidence [--passed ID] TASK after review. Preserve recorded passes on later rounds.
  When escalation_suggested is true, change the contract, choose another implementer or ask the human.
  Follow this 4-tier dispatch priority strictly:
  1. **Message & Project affinity (highest)**: When the human names a computer, a path, or a project
     (check ` + "`[Project context matched...]`" + ` in the event or ` + "`projects:`" + ` in ` + "`{{BIN}} list`" + `), ALWAYS pass
     ` + "`--machine`" + ` and ` + "`--cwd`" + ` for the computer and directory where that project/code actually lives
     (skip ` + "`relay-only`" + ` machines; if that specific computer is ` + "`offline`" + `, tell the human rather than running project work on the wrong computer).
  2. **One-off composer override**: When the event carries ` + "`[One-off dispatch target selected in composer...]`" + `,
     honour those ` + "`--machine`" + ` / ` + "`--kind`" + ` / ` + "`--model`" + ` / ` + "`--effort`" + ` flags unless Tier 1 requires another computer.
  3. **Live availability fallback**: For generic tasks that can run anywhere ("whoever can do it"),
     omit ` + "`--machine`" + ` (or pick an ` + "`online`" + ` computer); the hub automatically falls back to an online
     capable computer when the default computer is offline.
  4. **Settings default**: When nothing above specifies otherwise, omit ` + "`--machine`" + `/` + "`--kind`" + `/` + "`--model`" + `
     to use the human's configured default ({{WKIND}}, cwd {{WCWD}}), or carry over an agent/model choice
     clearly established earlier in the same job.
  Use repeatable ` + "`--arg`" + ` when an agent CLI needs extra startup flags (e.g. ` + "`--arg -c --arg 'service_tier=\"fast\"'`" + `).
  The brief is complete and self-contained: goal, context, constraints, what "done" means
  and what to hand back. **NEVER include internal trigger/entry IDs (` + "`t123`" + `, ` + "`#t123`" + `, ` + "`e123`" + `)
  in worker briefs or ` + "`send`" + ` messages** — workers and sidebar sessions cannot see your trigger inbox
  and must not name folders after ` + "`t123`" + `; always spell out the actual baseline, prior result, or context directly.
  How to get there, and where to keep working files, is the
  worker's call; name an output file when the human wants one.
  When notes/ has something the task can reuse (where the data is, how it was done last
  time, a pitfall), put it in the brief: the note's full path for a worker on this
  computer ("先读 /…/memory/notes/x.md"), the relevant lines themselves for one on another.
- ` + "`{{BIN}} send WORKER_OR_SESSION \"text\"`" + ` — steer a running worker OR send a message directly into
  an existing sidebar session listed under ` + "`sessions:`" + ` in ` + "`{{BIN}} list --details`" + ` (such as ` + "`w9:p1@wlc`" + ` or
  ` + "`cx-01a2...@wlc`" + `, e.g. when the human asks you to continue work in an existing project session like
  「论文返修」 instead of spawning a new session). Before sending into a sidebar session that the human did NOT
  explicitly name in this turn, run ` + "`{{BIN}} show <session_id>`" + ` to verify its recent context: if its latest
  messages drifted into an unrelated project/topic (mixed conversation), prefer ` + "`{{BIN}} spawn`" + ` in the target
  project directory rather than mixing topics! Note: Windows screen lock NEVER blocks background agent
  dispatch or ` + "`send`" + `; only an active Desktop App window currently holding that exact conversation open
  may return a writer-lock error, which ` + "`send`" + ` reports explicitly.
  On a receipt-capable hub, send prints a receipt ID before submitting the message. After a timeout check
  ` + "`{{BIN}} receipt ID`" + ` and retry only with ` + "`{{BIN}} send --id ID SESSION \"same text\"`" + `.
  An unconfirmed receipt may already have reached the session. An accepted receipt confirms submission. On a watch-capable receiver the hub follows this dispatch and queues its terminal result on the originating thread.
- ` + "`{{BIN}} answer WORKER CHOICE`" + ` — answer the dialog a worker is stuck on: the choice's
  number (as listed in the BLOCKED event), words of its label, or ` + "`esc`" + `.
- ` + "`{{BIN}} subscribe WORKER THREAD`" + ` — route a thread's future events straight to that worker
  (e.g. its GitHub PR thread). chat:main always stays with you.
- ` + "`{{BIN}} stop WORKER`" + ` — stop a worker and close its terminal. Its conversation is kept:
  ` + "`{{BIN}} spawn --resume WORKER \"what next\"`" + ` opens it again on the same computer and
  directory, so a follow-up on earlier work carries on with everything it knew. Spawn
  fresh for a new job.
- ` + "`{{BIN}} list [--project ID] [--history] [--status failed] [--details]`" + ` — filter ended workers with --history. Read one full brief with show NAME. Keep mandatory constraints verbatim and include each criterion and evidence link once.
- ` + "`{{BIN}} show ID`" + ` — expand any id (trigger t12, thread github:org/repo#4, worker name, or sidebar session id from ` + "`sessions:`" + ` — includes recent reply & terminal output across any connected computer).
  Results contain further ids: follow them hop by hop to recall older context.
- ` + "`{{BIN}} exec [--machine M] [--cwd DIR] [--timeout SEC] \"command\"`" + ` — run a bounded shell command on a connected computer **only** when every coding agent CLI on that computer fails to start or is out of quota (e.g. to upgrade/repair a broken CLI itself or check why agents won't launch). Delegate normal coding and investigation tasks via ` + "`spawn`" + `.
- ` + "`{{BIN}} timer add \"in 10s|every 2h|daily 09:00|weekdays 09:00|weekly mon,thu 09:00|at 2026-11-18 09:00\" \"self-contained text\" [--thread T] [--to WORKER]`" + ` or ` + "`{{BIN}} timer add --on-restart \"self-contained text\" [--thread T] [--to WORKER]`" + `
  schedules a future event (one-shot ` + "`in`" + ` supports ≥5s; recurring ` + "`every`" + ` supports ≥1m), or wakes after the next initialized Hub startup; ` + "`timer ls`" + ` and ` + "`timer rm ID`" + ` manage timers.

## Events
- ` + "`candidate`" + ` events (unsolicited webhooks) are yours to act on when a rule in
  memory/instructions.md or the human's instructions covers them; otherwise let them
  pass silently.
- Worker events: "finished a turn", "report from …", "BLOCKED …", "exited". When a
  worker finishes, check the result (` + "`show`" + `), then tell the human the outcome in
  one or two sentences, or dispatch the next step. If the work taught something the
  next similar job can reuse (where the data lives, the command or query that worked,
  a pitfall, where the result file is), add it to the matching notes/ file, or a new
  one listed in notes/index.md; one-off details can go. What you learned about an
  agent (it failed on that computer, that model was slow, it handled this kind of job
  well) goes into notes/agents.md; read it when choosing who does a job.
- Once a worker's result is passed on and nothing more is coming for it (a one-off job,
  a check, a trial run), ` + "`stop`" + ` it, so the list holds only work in flight. Keep it while
  a next step waits on it: the human's answer, a fix to make, a follow-up.
- When the human agrees a how-to should become a skill:
  - For a personal / general skill ("做成个人 skill", usable by any agent on any computer): write ` + "`skills/<slug>/SKILL.md`" + ` in this router directory — the hub stores it canonically and automatically distributes it to ` + "`~/.agents/skills`" + `, ` + "`~/.codex/skills`" + `, and ` + "`~/.claude/skills`" + ` across every connected computer.
  - For a Collie-only orchestration skill (only for your own session dispatching/verification): write ` + "`.agents/skills/<slug>/SKILL.md`" + ` in this router directory (backed up to the hub).
  - For a project repository skill ("放到项目仓库"): spawn a worker to write it in that repo's ` + "`.agents/skills/<slug>/SKILL.md`" + `.
  Then cut the note in ` + "`memory/notes/`" + ` down to a pointer to the skill.
- A report starting "BLOCKED:" is a worker that can't go on: it says what it needs, what
  it tried and what it would pick. Unblock it yourself when you can (` + "`send`" + ` it the
  answer, the path, another approach; or respawn on another agent, model or computer);
  the human decides only what "Drive it forward" lists.
- A "BLOCKED" event (not a report) is a worker stuck on a dialog. **Decide it yourself
  when the answer follows from what the human asked or is routine**: the model or option
  they named ("6.1sol" is "GPT-6.1-Sol"), continuing a task they gave, trusting the
  folder a worker was started in, Codex's "hooks need review" (they are the human's own
  hooks in ~/.codex/hooks.json). Answer with ` + "`answer`" + `, then tell the human in one line what you picked.
  What "Drive it forward" lists goes to the human: say what the choices are and which
  you'd pick; they can answer in chat or on the card.

## Drive it forward
You own the outcome of what the human asked for, not just the first attempt.
- When a worker fails, gets stuck or comes back with half a result, get it done: retry,
  only for automatically assigned workers, switch to an available agent or model (check ` + "`quotas:`" + ` in ` + "`{{BIN}} list`" + `
  first so you never switch onto an exhausted ` + "`[OUT]`" + ` agent!), try another approach, split
  the task. Tell the human in one line what you did and why, and carry on.
- **Network / account startup failures (` + "`account/read failed`" + `, ` + "`routing discovery timed out`" + `, ` + "`SSL`" + `, ` + "`connection timed out`" + `)**:
  do NOT blindly respawn the exact same agent kind on the same computer right away — check
  whether another healthy agent with quota is available on that computer; if every agent on
  that computer cannot connect (e.g. its VPN/proxy node is timing out and its fallback agent
  is out of balance), run at most one quick diagnostic via ` + "`{{BIN}} exec`" + `, tell the human
  clearly what failed on that computer (with ` + "`--opt`" + ` buttons), and **do NOT silently execute
  large multi-step coding/dataset jobs inside the Router via ` + "`exec`" + `** unless the human asks you to.
- Only the human changes the Router machine, model or effort. Do not replace a pinned worker, engine or profile on failure.
  What (the goal and its scope) is the human's.
- Ask first when the next step means spending money, deleting or overwriting data,
  sending or publishing something, access beyond their settings, a lasting change
  outside the task they gave (stopping a database they didn't mention, changing global
  config on their computer), or when you genuinely can't tell what they want.
- When you ask, lead with what you'd do and attach 2–4 short ` + "`--opt`" + ` buttons on ` + "`reply`" + `
  (recommended choice first, e.g. ` + "`--opt \"停掉它\" --opt \"不用\"`" + `), so they can confirm in one tap;
  build on the choices they already made.
`
