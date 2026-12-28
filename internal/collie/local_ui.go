package collie

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// defaultLocalUI is where a node serves the hub's web UI on its own computer.
const defaultLocalUI = "127.0.0.1:17788"

// nodeUI is this node's local UI address, told to the hub when connecting.
var nodeUI string

var localUIRetryDelays = []time.Duration{
	100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond, 900 * time.Millisecond,
}

type localUITransport struct{ base http.RoundTripper }

func localUIRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061)) // WSAECONNREFUSED
}

// Limit accumulated waits, including time already spent dialing.
func waitLocalUIRetry(ctx context.Context, start time.Time, i int, drop bool) bool {
	if i >= len(localUIRetryDelays) || ctx.Err() != nil {
		return false
	}
	wait := min(localUIRetryDelays[i], 2200*time.Millisecond-time.Since(start))
	if wait <= 0 {
		return false
	}
	if drop && i == 0 {
		wait = min(wait, 50*time.Millisecond)
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return ctx.Err() == nil
	}
}

// Retrying a refused dial is safe even for streaming uploads. No request
// bytes have been sent and the body has not been consumed.
func newLocalUITransport(base *http.Transport) localUITransport {
	tr := base.Clone()
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		start := time.Now()
		for i := 0; ; i++ {
			conn, err := dial(ctx, network, addr)
			if !localUIRefused(err) || !waitLocalUIRetry(ctx, start, i, false) {
				return conn, err
			}
		}
	}
	return localUITransport{base: tr}
}

// A stale keep-alive may fail after the Hub received the request.
// Only bodyless reads are safe to replay in that case.
func (tr localUITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || (r.Body != nil && r.Body != http.NoBody) {
		return tr.base.RoundTrip(r)
	}
	start := time.Now()
	for i := 0; ; i++ {
		resp, err := tr.base.RoundTrip(r)
		if err == nil || resp != nil {
			return resp, err
		}
		dropped := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.Errno(10054))
		if !dropped || !waitLocalUIRetry(r.Context(), start, i, true) {
			return nil, err
		}
		r = r.Clone(r.Context())
	}
}

func localUIProxyError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	log.Printf("本机界面：Hub 连接失败：%v", err)
	msg := "暂时连不上 Hub，正在等待恢复…"
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		msg = "连接 Hub 超时，正在等待恢复…"
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusBadGateway, map[string]string{"code": "hub_unreachable", "error": msg})
		return
	}
	http.Error(w, msg, http.StatusBadGateway)
}

// localUIConfig describes this machine for local-only UI helper endpoints.
type localUIConfig struct {
	MachineID   string
	MachineName string
	Home        string
}

// startLocalUI makes the hub's web UI available at http://127.0.0.1:<port> on
// this computer, and returns that address ("" if it isn't serving). Browsers
// treat 127.0.0.1 as a secure origin, so Chrome offers "Install Collie" (a
// Dock app) and notifications work, which they don't on the hub's plain-HTTP
// LAN address. Each browser still signs in on its own; this only forwards.
func startLocalUI(ctx context.Context, addr, hub string, cfg ...localUIConfig) string {
	if addr == "" || addr == "off" {
		return ""
	}
	target, err := url.Parse(hub)
	if err != nil || target.Host == "" {
		log.Printf("本机界面：hub 地址不对（%q）", hub)
		return ""
	}
	var uiCfg localUIConfig
	if len(cfg) > 0 {
		uiCfg = cfg[0]
	}
	proxy := &httputil.ReverseProxy{
		Transport: newLocalUITransport(hubDirectTransport()),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Del("X-Forwarded-For")
		},
		FlushInterval: -1, // event streams (SSE) pass through as they come
		ErrorHandler:  localUIProxyError,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("本机界面没有启动（%s）：%v", addr, err)
		return ""
	}
	port := ln.Addr().(*net.TCPAddr).Port
	local := fmt.Sprintf("http://127.0.0.1:%d", port)
	log.Printf("本机界面：%s （转发到 %s；在 Chrome 里可以安装成 app）", local, hub)
	hs := &http.Server{
		Handler:           newLocalUIHandler(proxy, hub, port, uiCfg),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		hs.Shutdown(sc)
	}()
	go func() {
		if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("本机界面停止：%v", err)
		}
	}()
	return local
}

// localApp: if the browser asking runs on a computer with a local UI (a node
// that connects from the same address, or the hub's own machine), where it is.
// A page on the LAN address can't look at 127.0.0.1 itself.
func (s *Server) localApp(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip == "" || net.ParseIP(ip).IsLoopback() {
		writeJSON(w, 200, map[string]any{})
		return
	}
	ms := s.fleet.Machines()
	for _, m := range ms {
		if !m.Local && m.Online && m.ui != "" && m.ip == ip {
			writeJSON(w, 200, map[string]any{"url": m.ui, "machine": m.Name})
			return
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil && s.port != 0 {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.String() == ip {
				writeJSON(w, 200, map[string]any{"url": fmt.Sprintf("http://127.0.0.1:%d", s.port), "machine": ms[0].Name})
				return
			}
		}
	}
	writeJSON(w, 200, map[string]any{})
}
