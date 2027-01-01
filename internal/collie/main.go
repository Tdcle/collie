// Package collie is the hub, node and CLI behind the collie command.
package collie

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/lihuanyu0w0/collie/web"
)

// version is what `collie version` prints; the main package passes it in.
var version = "dev"

// Main runs the collie command with os.Args.
func Main(v string) {
	version = v
	log.SetOutput(safeLog{log.Writer()})
	cleanupOldBinary()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println("collie", version)
			return
		}
		if os.Args[1] == "node" {
			runNode(os.Args[2:])
			return
		}
		if os.Args[1] == "daemon" {
			runDaemon(os.Args[2:])
			return
		}
		if _, ok := cliCommands[os.Args[1]]; ok {
			runCLI(os.Args[1], os.Args[2:])
			return
		}
		if os.Args[1] == "serve" {
			os.Args = append(os.Args[:1], os.Args[2:]...)
		} else if !strings.HasPrefix(os.Args[1], "-") {
			fmt.Fprintf(os.Stderr, "collie: unknown command %q\nrun `collie --help` for usage\n", os.Args[1])
			os.Exit(1)
		}
	}
	serve()
}

func serve() {
	home, _ := os.UserHomeDir()
	dir := collieDir()
	addr := flag.String("addr", envOr("COLLIE_ADDR", "0.0.0.0:7788"), "listen address")
	token := flag.String("token", "", "access token (default: generated and stored in ~/.collie/token)")
	publicURL := flag.String("url", os.Getenv("COLLIE_URL"), "address phones and computers should use, e.g. http://10.0.0.5:7788 (default: detected LAN addresses)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: collie [serve] [flags]          run the hub\n       collie node --hub <addr> --code <c>   join this computer to a hub\n       collie pair [--computer]              new pairing code\n       collie backup [--out PATH] [--dir DIR] [--include-secrets] [--json]  create a verified Hub backup\n       collie restore <archive> [--dir DIR] [--dry-run] [--force] [--json]  verify and restore a Hub backup\n       collie queue list [--target <name>] [--limit <n>] [--before <id>]\n       collie queue cancel tID\n       collie reply|say|spawn|send|receipt|report|subscribe|stop|show|list|timer|hook …\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *token == "" {
		*token = os.Getenv("COLLIE_TOKEN")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	hubLock, err := acquireHubDirLock(dir)
	if err != nil {
		log.Fatal(err)
	}
	defer hubLock.Close()
	if *token == "" {
		*token = loadOrCreateToken(filepath.Join(dir, "token"), filepath.Join(home, ".config/collie/token"))
	} else {
		os.WriteFile(filepath.Join(dir, "token"), []byte(*token+"\n"), 0o600)
	}

	host, _ := os.Hostname()
	host = strings.TrimSuffix(host, ".local")
	srv := &Server{fleet: newFleet(host, home), token: *token, home: home, web: web.FS}
	if *publicURL != "" {
		srv.publicURLs = strings.Split(*publicURL, ",")
	}
	sup, err := newSuper(srv, dir)
	if err != nil {
		log.Fatalf("open %s: %v", dir, err)
	}
	srv.sup = sup
	srv.initReceipts(dir)
	srv.initEngines()
	defer srv.closeEngines()
	srv.fleet.local.EngineCaps = srv.engineCapabilities()
	srv.auths = newAuth(sup.db, *token)
	if hn := srv.auths.HubName(); hn != "" {
		srv.fleet.RenameMachine("hub", hn)
	}
	srv.fleet.onChange = sup.wakeSubscribers
	srv.pruneOrphanMachineState()
	srv.backfillCollieWorkers()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	tcp := ln.Addr().(*net.TCPAddr)
	srv.port = tcp.Port
	// The CLI (used by router and worker sessions) finds the server here.
	os.WriteFile(filepath.Join(dir, "addr"), []byte(fmt.Sprintf("127.0.0.1:%d\n", tcp.Port)), 0o600)
	printBanner(os.Stdout, srv, tcp)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go srv.reapReplay(ctx)
	go sup.sampleStorage(ctx)
	go srv.warmEvalStorageAsync(ctx)
	go sup.autoStorageGC(ctx)
	go sup.offlineQueueSweepLoop(ctx)
	go srv.runUpdateLoop(ctx)
	go srv.runCLIUpdateLoop(ctx)
	defer stop()
	runDone := make(chan struct{})
	go func() { defer close(runDone); sup.Run(ctx) }()
	go srv.refreshHostProjects(ctx)
	go srv.warmMachineModelsAsync("", srv.fleet.localAgents(home, false))
	go srv.warmCLIUpdatesAsync("")

	hs := &http.Server{Handler: srv.Routes(), ReadHeaderTimeout: 10 * time.Second}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			select {
			case <-ticker.C:
				srv.auths.save()
			case <-ctx.Done():
			}
		}
		srv.auths.save()
		sc, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		hs.Shutdown(sc)
	}()
	if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	<-shutdownDone
	<-runDone
	if release, err := sup.drainDeliveries(); err != nil {
		log.Printf("save shutdown deliveries: %v", err)
	} else {
		defer release()
	}
	os.Remove(filepath.Join(dir, "addr"))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func loadOrCreateToken(path, legacy string) string {
	for _, p := range []string{path, legacy} {
		if b, err := os.ReadFile(p); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				if p != path {
					os.WriteFile(path, []byte(t+"\n"), 0o600)
				}
				return t
			}
		}
	}
	buf := make([]byte, 16)
	rand.Read(buf)
	t := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		log.Printf("warning: could not persist token: %v", err)
	}
	return t
}

// Strip query strings even from URLs embedded in transport errors.
var logQuery = regexp.MustCompile(`[?][^[:space:]"<>]*`)

type safeLog struct{ io.Writer }

func (l safeLog) Write(b []byte) (int, error) {
	if _, err := l.Writer.Write(logQuery.ReplaceAll(b, nil)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func printBanner(w io.Writer, s *Server, a *net.TCPAddr) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  collie · herding your agents")
	fmt.Fprintln(w)
	addrs := []string{fmt.Sprintf("http://127.0.0.1:%d", a.Port)}
	if a.IP.IsUnspecified() {
		addrs = s.addresses(nil)
	} else if !a.IP.IsLoopback() {
		addrs = []string{fmt.Sprintf("http://%s:%d", a.IP, a.Port)}
	}
	for _, h := range addrs {
		if u, err := url.Parse(h); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			fmt.Fprintf(w, "  %s://%s/\n", u.Scheme, u.Host)
		}
	}
	fmt.Fprintln(w, "  需要配对时运行 collie pair")
	if a.IP.IsLoopback() {
		fmt.Fprintln(w, "\n  只监听本机。要让手机和其他电脑连进来，用 -addr 0.0.0.0:7788")
		fmt.Fprintln(w)
		return
	}
}
