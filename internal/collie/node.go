package collie

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"
)

// A node joins this computer to a Collie hub. It dials out to the hub (so
// laptops behind NAT work, and no port is opened here), keeps one multiplexed
// connection, and serves "http" streams the hub opens on it for this
// computer's node API: structured engines, transcripts, directories, quotas.
type nodeConfig struct {
	Hub   string `json:"hub"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

func nodeConfigPath() string { return filepath.Join(collieDir(), "node.json") }

func loadNodeConfig() (nodeConfig, bool) {
	var c nodeConfig
	b, err := os.ReadFile(nodeConfigPath())
	if err != nil || json.Unmarshal(b, &c) != nil || c.Hub == "" || c.Token == "" {
		return c, false
	}
	return c, true
}

const (
	nodeExitRevoked = 78
	nodeExitLocked  = 79
)

func runNode(args []string) {
	if code := runNodeContext(context.Background(), args); code != 0 {
		os.Exit(code)
	}
}

func runNodeContext(parent context.Context, args []string) int {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	host = strings.TrimSuffix(host, ".local")
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	hub := fs.String("hub", "", "hub address, e.g. http://10.0.0.5:7788")
	code := fs.String("code", "", "pairing code shown by the hub (first time only)")
	name := fs.String("name", host, "how this computer is shown on the hub")
	pairOnly := fs.Bool("pair-only", false, "join the hub and exit (a service runs `collie node` afterwards)")
	daemonFlag := fs.Bool("daemon", false, "after pairing, start background daemon supervisor and register logon auto-start")
	ui := fs.String("ui", envOr("COLLIE_UI", defaultLocalUI), "serve the hub's web UI on this computer at this address (off: don't)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: collie node --hub <address> --code <pairing code>   (first time)\n       collie node                                          (afterwards)\n\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	dir := collieDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	cfg, ok := loadNodeConfig()
	if *code != "" {
		if *hub == "" {
			*hub = cfg.Hub
		}
		if *hub == "" {
			fs.Usage()
			return 2
		}
		var err error
		if cfg, err = pairNode(*hub, *code, *name, host, home); err != nil {
			fmt.Fprintln(os.Stderr, "配对失败：", err)
			return 1
		}
		fmt.Printf("  已加入 %s，这台电脑在 hub 上叫「%s」(%s)\n", cfg.Hub, cfg.Name, cfg.ID)
		if *pairOnly {
			return 0
		}
		if *daemonFlag || (runtime.GOOS == "windows" && os.Getenv("COLLIE_SUPERVISED") == "") {
			var svcArgs []string
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "name", "ui":
					svcArgs = append(svcArgs, "--"+f.Name, f.Value.String())
				}
			})
			if err := daemonStart("node", svcArgs); err != nil {
				fmt.Fprintln(os.Stderr, "启动后台守护失败：", err)
				return 1
			}
			fmt.Println("  已启动后台常驻守护进程，并已配置开机/登录自启（可随时关闭当前窗口）。")
			return 0
		}
	} else if !ok {
		fmt.Fprintln(os.Stderr, "这台电脑还没加入 hub。先在 hub 的「设备 → 连接电脑」里拿到命令，形如：\n  collie node --hub http://<hub 地址>:7788 --code <配对码>")
		return 2
	} else if *hub != "" {
		cfg.Hub = strings.TrimRight(*hub, "/")
	}

	// Without --name, keep the name chosen when this computer joined.
	named := false
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "name" })
	if !named && cfg.Name != "" {
		*name = cfg.Name
	}

	lock, err := acquireNodeDirLock(dir, *name)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errNodeDirLocked) {
			return nodeExitLocked
		}
		return 1
	}
	defer lock.Close()

	bin, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	bin = stableBin(bin, dir)
	srv := &Server{fleet: newFleet(host, home), home: home, node: true}
	srv.initReceipts(dir)
	if srv.receipts != nil {
		defer srv.receipts.Close()
		srv.receiptReader, err = openReadOnlyDB(filepath.Join(dir, "herd.db"), nil)
		if err != nil {
			log.Printf("worker discovery unavailable: %v", err)
		} else {
			defer srv.receiptReader.Close()
		}
	}
	srv.initEngines()
	defer srv.closeEngines()
	caps := strings.Join(srv.engineCapabilities(), " ")
	api := srv.NodeRoutes()

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go srv.reapReplay(ctx)
	defer stop()
	nodeUI = startLocalUI(ctx, *ui, cfg.Hub, localUIConfig{MachineID: cfg.ID, MachineName: *name, Home: home})
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := nodeSession(ctx, cfg, *name, host, home, bin, api, caps)
		if errors.Is(err, errRevoked) {
			fmt.Fprintln(os.Stderr, "hub 拒绝了这台电脑（可能已在设备列表里移除）。重新配对：collie node --hub", cfg.Hub, "--code <新配对码>")
			return nodeExitRevoked
		}
		if ctx.Err() != nil {
			break
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		delay := nodeRetryDelay(backoff)
		log.Printf("hub 连接断开：%v；%s 后重连", err, delay)
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		backoff = min(30*time.Second, backoff*2)
	}
	return 0
}

func pairNode(hub, code, name, hostname, home string) (nodeConfig, error) {
	hub = strings.TrimRight(strings.TrimSpace(hub), "/")
	if !strings.Contains(hub, "://") {
		hub = "http://" + hub
	}
	body, _ := json.Marshal(map[string]string{
		"code":     code,
		"kind":     "machine",
		"name":     name,
		"os":       runtime.GOOS + "/" + runtime.GOARCH,
		"hostname": hostname,
		"home":     home,
	})
	tr := &http.Transport{Proxy: nil}
	if strings.HasPrefix(strings.ToLower(hub), "https://") {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	// Dial the hub directly, as nodeSession does: a sandbox's http_proxy
	// usually can't reach a hub on the private network and answers 502.
	direct := &http.Client{Timeout: 30 * time.Second, Transport: tr}
	resp, err := direct.Post(hub+"/api/pair", "application/json", bytes.NewReader(body))
	if err != nil {
		return nodeConfig{}, fmt.Errorf("连不上 hub %s：%v", hub, err)
	}
	defer resp.Body.Close()
	var out struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
		Error string `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 || out.Token == "" {
		if out.Error == "" {
			// The hub always explains itself in JSON; a bare status came from
			// something in between (a sandbox egress gateway, a proxy).
			out.Error = resp.Status + "：这不是 hub 的回复，是中间的网关或代理回的"
			if sv := resp.Header.Get("Server"); sv != "" {
				out.Error += "（Server: " + sv + "）"
			}
			out.Error += "。这台机器可能连不到 " + hub + "，试试 curl --noproxy '*' " + hub + "（能打开 hub 页面才对）"
		}
		return nodeConfig{}, errors.New(out.Error)
	}
	effName := name
	if out.Name != "" {
		effName = out.Name
	}
	cfg := nodeConfig{Hub: hub, ID: out.ID, Name: effName, Token: out.Token}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(nodeConfigPath(), b, 0o600); err != nil {
		return cfg, err
	}
	return cfg, nil
}

var errRevoked = errors.New("revoked")

const nodeStreamHeaderTimeout = 5 * time.Second

func nodeSession(ctx context.Context, cfg nodeConfig, name, hostname, home, bin string, api http.Handler, caps ...string) error {
	u, err := url.Parse(cfg.Hub)
	if err != nil {
		return err
	}
	addr := u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(u.Hostname(), map[string]string{"https": "443"}[u.Scheme])
		if u.Scheme != "https" {
			addr = net.JoinHostPort(u.Hostname(), "80")
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var conn net.Conn
	if u.Scheme == "https" {
		td := &tls.Dialer{
			NetDialer: &d,
			Config:    &tls.Config{ServerName: u.Hostname(), InsecureSkipVerify: net.ParseIP(u.Hostname()) != nil},
		}
		conn, err = td.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", strings.TrimRight(cfg.Hub, "/")+"/api/node/connect", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "collie-node")
	req.Header.Set("X-Collie-Name", name)
	req.Header.Set("X-Collie-Hostname", hostname)
	req.Header.Set("X-Collie-Home", home)
	req.Header.Set("X-Collie-OS", runtime.GOOS+"/"+runtime.GOARCH)
	req.Header.Set("X-Collie-Bin", bin)
	req.Header.Set("X-Collie-Engine-Caps", strings.Join(caps, " "))
	req.Header.Set("X-Collie-Version", version)
	req.Header.Set("X-Collie-Attempt-Receipts", "1")
	req.Header.Set("X-Collie-Send-Receipts", "1")
	req.Header.Set("X-Collie-Agents", agentsHeader(localAgents(home, true)))
	if nodeUI != "" {
		req.Header.Set("X-Collie-UI", nodeUI)
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := req.Write(conn); err != nil {
		conn.Close()
		return err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return err
	}
	if resp.StatusCode == 401 {
		conn.Close()
		return errRevoked
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return fmt.Errorf("hub answered %s", resp.Status)
	}
	conn.SetDeadline(time.Time{})

	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ycfg.KeepAliveInterval = 15 * time.Second
	sess, err := yamux.Server(&bufConn{Conn: conn, r: br}, ycfg)
	if err != nil {
		conn.Close()
		return err
	}
	defer sess.Close()
	log.Printf("已连接 hub %s（本机：%s）", cfg.Hub, name)

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	ln := &chanListener{ch: make(chan net.Conn), done: make(chan struct{}), addr: conn.LocalAddr()}
	hs := &http.Server{
		Handler:           api,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return sessCtx },
	}
	go hs.Serve(ln)
	defer hs.Close()
	go func() {
		select {
		case <-ctx.Done():
			sess.Close()
		case <-sess.CloseChan():
		}
		sessCancel()
	}()

	var streams sync.WaitGroup
	defer func() { sessCancel(); ln.Close(); sess.Close(); streams.Wait() }()
	for {
		st, err := sess.Accept()
		if err != nil {
			ln.Close()
			return err
		}
		streams.Add(1)
		go func(st net.Conn) {
			defer streams.Done()
			kind, err := readLineDeadline(st, nodeStreamHeaderTimeout)
			if err != nil {
				st.Close()
				return
			}
			switch kind {
			case "http":
				select {
				case ln.ch <- st:
				case <-ln.done:
					st.Close()
				}
			default:
				st.Close()
			}
		}(st)
	}
}

// readLine reads one "\n"-terminated header without buffering past it.
func readLine(c net.Conn) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for len(b) < 32 {
		if _, err := c.Read(one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return string(b), nil
		}
		b = append(b, one[0])
	}
	return "", errors.New("header too long")
}

// readLineDeadline bounds header reading by timeout and clears the deadline on success.
func readLineDeadline(c net.Conn, timeout time.Duration) (string, error) {
	if timeout > 0 {
		_ = c.SetReadDeadline(time.Now().Add(timeout))
	}
	line, err := readLine(c)
	if err != nil {
		return "", err
	}
	if timeout > 0 {
		_ = c.SetReadDeadline(time.Time{})
	}
	return line, nil
}

// chanListener hands tunnel streams to an http.Server.
type chanListener struct {
	ch   chan net.Conn
	done chan struct{}
	addr net.Addr
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

func nodeRetryDelay(backoff time.Duration) time.Duration {
	ceiling := min(backoff, 30*time.Second)
	return ceiling - rand.N(ceiling/4)
}
func bridgeNodeStream(ctx context.Context, st, h net.Conn) {
	closeBoth := func() { st.Close(); h.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		io.Copy(h, st)
		if cw, ok := h.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		} else {
			h.Close()
		}
	}()
	io.Copy(st, h)
	closeBoth()
	<-done
}
