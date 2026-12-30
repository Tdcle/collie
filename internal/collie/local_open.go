package collie

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	localAuthCacheTTL = 5 * time.Minute
	localAuthCacheMax = 64
	localAuthTimeout  = 5 * time.Second
	maxLocalOpenBody  = 16 << 10
)

var (
	localFileOpener = defaultLocalFileOpener

	reLocalOpenHashLine  = regexp.MustCompile(`(?i)#L\d+(?:C\d+)?(?:-L?\d+(?:C\d+)?)?$`)
	reLocalOpenColonLine = regexp.MustCompile(`:\d+(?::\d+)?$`)

	localOpenBlockedExts = map[string]bool{
		".exe": true, ".msi": true, ".msp": true, ".bat": true, ".cmd": true,
		".com": true, ".ps1": true, ".psm1": true, ".vbs": true, ".vbe": true,
		".js": true, ".jse": true, ".wsf": true, ".wsh": true, ".scr": true,
		".hta": true, ".lnk": true, ".reg": true, ".pif": true, ".cpl": true,
		".dll": true, ".inf": true,
	}
)

func defaultLocalFileOpener(path, action string) error {
	switch action {
	case "open":
		return openLocalPath(path)
	case "reveal":
		return revealLocalPath(path)
	default:
		return errors.New("不支持的操作")
	}
}

type localAuthCache struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]time.Time
	now     func() time.Time
}

func newLocalAuthCache() *localAuthCache {
	return &localAuthCache{
		entries: make(map[[sha256.Size]byte]time.Time),
		now:     time.Now,
	}
}

func (c *localAuthCache) get(key [sha256.Size]byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.entries[key]
	if !ok {
		return false
	}
	if !exp.After(c.now()) {
		delete(c.entries, key)
		return false
	}
	return true
}

func (c *localAuthCache) set(key [sha256.Size]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= localAuthCacheMax {
		for k, exp := range c.entries {
			if !exp.After(now) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= localAuthCacheMax {
			var oldestKey [sha256.Size]byte
			var oldestExp time.Time
			first := true
			for k, exp := range c.entries {
				if first || exp.Before(oldestExp) {
					oldestKey = k
					oldestExp = exp
					first = false
				}
			}
			if !first {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = now.Add(localAuthCacheTTL)
}

type localOpenHandler struct {
	hubBase    string
	listenPort int
	cfg        localUIConfig
	authCache  *localAuthCache
	httpClient *http.Client
	pickDir    localDirPicker
	notify     func(string, *localNotification) bool
}

func newLocalOpenHandler(hubBase string, listenPort int, cfg localUIConfig) *localOpenHandler {
	return &localOpenHandler{
		hubBase:    strings.TrimRight(hubBase, "/"),
		listenPort: listenPort,
		cfg:        cfg,
		authCache:  newLocalAuthCache(),
		pickDir:    pickLocalDir,
		notify:     desktopNotify,
		httpClient: &http.Client{
			Transport: hubDirectTransport(),
			Timeout:   localAuthTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func newLocalUIHandler(proxy http.Handler, hubBase string, listenPort int, cfg localUIConfig) http.Handler {
	lo := newLocalOpenHandler(hubBase, listenPort, cfg)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_local/info":
			lo.handleInfo(w, r)
			return
		case "/_local/open":
			lo.handleOpen(w, r)
			return
		case "/_local/pick-dir":
			lo.handlePickDir(w, r)
			return
		case "/_local/notify":
			lo.handleNotify(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func (lo *localOpenHandler) handleInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !isLoopbackRemote(r.RemoteAddr) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if status, msg := lo.checkHubAuth(r); status != http.StatusOK {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"machine_id":   lo.cfg.MachineID,
		"machine_name": lo.cfg.MachineName,
		"os":           runtime.GOOS,
		"can_open":     true,
		"can_reveal":   true,
		"can_pick_dir": lo.pickDir != nil,
		"notify":       lo.notifyDesktop(r, nil),
	})
}

type localNotification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Hash  string `json:"hash"`
	Tag   string `json:"tag"`
}

// A nil notification probes the current WebView instance. Ordinary browsers
// using this same Node proxy never opt into another window's tray.
func (lo *localOpenHandler) notifyDesktop(r *http.Request, n *localNotification) bool {
	token := r.Header.Get("X-Collie-Desktop")
	return token != "" && len(token) <= 64 && lo.notify(token, n)
}

func (lo *localOpenHandler) handleNotify(w http.ResponseWriter, r *http.Request) {
	var n localNotification
	if !lo.authorizeLocalPost(w, r) || !readLocalBody(w, r, &n, false) {
		return
	}
	n.Title, n.Body = strings.TrimSpace(n.Title), strings.TrimSpace(n.Body)
	pane, isPane := strings.CutPrefix(n.Hash, "#/p/")
	if n.Title == "" || n.Body == "" || strings.ContainsRune(n.Title+n.Body+n.Hash, 0) ||
		(n.Hash != "#/collie" && (!isPane || pane == "" || strings.ContainsAny(pane, "/?#\r\n"))) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的通知内容或跳转目标"})
		return
	}
	if !lo.notifyDesktop(r, &n) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Windows 桌面通知不可用"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type localOpenRequest struct {
	Path   string `json:"path"`
	Action string `json:"action,omitempty"`
	Reveal bool   `json:"reveal,omitempty"`
}

func resolveLocalOpenAction(req localOpenRequest) (string, error) {
	action := strings.TrimSpace(req.Action)
	if req.Reveal {
		if action != "" && action != "reveal" {
			return "", errors.New("不支持的操作")
		}
		return "reveal", nil
	}
	if action != "open" && action != "reveal" {
		return "", errors.New("不支持的操作")
	}
	return action, nil
}

type localRevealSpec struct {
	Name    string
	Args    []string
	CmdLine string // Windows only: exact command line explorer.exe /select,"<abs_path>"
}

func buildLocalRevealSpec(goos, absPath string) (localRevealSpec, error) {
	p := strings.TrimSpace(absPath)
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return localRevealSpec{}, errors.New("路径包含非法字符")
	}
	switch goos {
	case "windows":
		cleaned := winClean(p)
		if !isWindowsDrivePath(cleaned) || strings.Contains(cleaned, `"`) {
			return localRevealSpec{}, errors.New("仅支持有效的 Windows 绝对路径")
		}
		return localRevealSpec{
			Name:    "explorer.exe",
			CmdLine: `explorer.exe /select,"` + cleaned + `"`,
		}, nil
	case "darwin":
		if !strings.HasPrefix(p, "/") {
			return localRevealSpec{}, errors.New("仅支持绝对路径")
		}
		return localRevealSpec{
			Name: "open",
			Args: []string{"-R", path.Clean(p)},
		}, nil
	default:
		slash := strings.ReplaceAll(p, `\`, "/")
		if !strings.HasPrefix(slash, "/") {
			return localRevealSpec{}, errors.New("仅支持绝对路径")
		}
		return localRevealSpec{
			Name: "xdg-open",
			Args: []string{path.Dir(path.Clean(slash))},
		}, nil
	}
}

// All local UI actions must pass the same checks before parsing paths or
// invoking the shell. Clients without Fetch Metadata still need the local
// header, a valid Origin (if sent) and an authenticated Hub session.
func (lo *localOpenHandler) authorizeLocalPost(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return false
	}
	sites := r.Header.Values("Sec-Fetch-Site")
	if !isLoopbackRemote(r.RemoteAddr) || r.Header.Get("X-Collie-Local") != "1" ||
		!lo.checkOrigin(r) || len(sites) > 1 || (len(sites) == 1 && sites[0] != "same-origin") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return false
	}
	if status, msg := lo.checkHubAuth(r); status != http.StatusOK {
		writeJSON(w, status, map[string]string{"error": msg})
		return false
	}
	return true
}

func readLocalBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLocalOpenBody))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体过大"})
			return false
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "读取请求失败"})
		return false
	}
	if optional && len(bytes.TrimSpace(rawBody)) == 0 {
		return true
	}
	if err := json.Unmarshal(rawBody, dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return false
	}
	return true
}

func (lo *localOpenHandler) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req localOpenRequest
	if !lo.authorizeLocalPost(w, r) || !readLocalBody(w, r, &req, false) {
		return
	}
	action, err := resolveLocalOpenAction(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	cleaned, err := normalizeLocalOpenPath(req.Path, lo.cfg.Home)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "本机未找到该文件或目录"})
			return
		}
		if errors.Is(err, os.ErrPermission) || os.IsPermission(err) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "无权限访问该文件或目录"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法访问该路径"})
		return
	}
	if secretPath(lo.cfg.Home, cleaned) || secretFile(lo.cfg.Home, info) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "无权限访问该文件或目录"})
		return
	}
	if action == "open" && !info.IsDir() && isBlockedLocalOpenExt(cleaned) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "可执行文件不支持直接打开，请使用「在文件夹中显示」"})
		return
	}
	if err := localFileOpener(cleaned, action); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (lo *localOpenHandler) checkHubAuth(r *http.Request) (int, string) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	cookieHeader := strings.TrimSpace(strings.Join(r.Header.Values("Cookie"), "; "))
	if authHeader == "" && cookieHeader == "" {
		return http.StatusUnauthorized, "unauthorized"
	}
	key := sha256.Sum256([]byte(authHeader + "\n" + cookieHeader))
	if lo.authCache.get(key) {
		return http.StatusOK, ""
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, lo.hubBase+"/api/session", nil)
	if err != nil {
		return http.StatusBadGateway, "暂时连不上 Hub，无法校验登录状态"
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if cookieHeader != "" {
		req.Header.Set("Cookie", cookieHeader)
	}
	resp, err := lo.httpClient.Do(req)
	if err != nil {
		return http.StatusBadGateway, "暂时连不上 Hub，无法校验登录状态"
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return http.StatusUnauthorized, "unauthorized"
	}
	lo.authCache.set(key)
	return http.StatusOK, ""
}

func (lo *localOpenHandler) checkOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	u, err := url.Parse(origins[0])
	if err != nil || !strings.EqualFold(u.Scheme, "http") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	originPort := u.Port()
	if originPort == "" {
		originPort = "80"
	}
	if lo.listenPort > 0 {
		return originPort == strconv.Itoa(lo.listenPort)
	}
	reqHostPort := "80"
	if _, p, err := net.SplitHostPort(r.Host); err == nil && p != "" {
		reqHostPort = p
	}
	return originPort == reqHostPort
}

func isLoopbackRemote(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isBlockedLocalOpenExt(path string) bool {
	base := strings.TrimRight(filepath.Base(path), ". ")
	return localOpenBlockedExts[strings.ToLower(filepath.Ext(base))]
}

func normalizeLocalOpenPath(raw, home string) (string, error) {
	return normalizeLocalPath(raw, home, true)
}

func normalizeLocalPath(raw, home string, stripLine bool) (string, error) {
	if strings.IndexByte(raw, 0) >= 0 {
		return "", errors.New("路径包含非法字符")
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("路径不能为空")
	}
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return "", errors.New("不支持打开网络地址或 file:// 链接")
	}
	if strings.HasPrefix(lower, `\\?\unc\`) || strings.HasPrefix(lower, `//?/unc/`) ||
		strings.HasPrefix(lower, `\\.\unc\`) || strings.HasPrefix(lower, `//./unc/`) {
		return "", errors.New("不支持打开远程网络路径")
	}
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `//?/`) {
		rest := p[4:]
		if !isWindowsDrivePath(rest) {
			return "", errors.New("不支持的扩展路径")
		}
		p = rest
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) {
		return "", errors.New("不支持打开远程网络路径")
	}

	if stripLine {
		p = reLocalOpenHashLine.ReplaceAllString(p, "")
		if loc := reLocalOpenColonLine.FindStringIndex(p); loc != nil && loc[0] > 0 && !(loc[0] == 1 && isASCIIAlpha(p[0])) {
			p = p[:loc[0]]
		}
		if p == "" {
			return "", errors.New("路径不能为空")
		}
	}

	if p == "~" {
		if home == "" {
			return "", errors.New("无法展开用户主目录")
		}
		p = home
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home == "" {
			return "", errors.New("无法展开用户主目录")
		}
		p = filepath.Join(home, p[2:])
	}

	if !filepath.IsAbs(p) {
		return "", errors.New("仅支持绝对路径")
	}
	cleaned := filepath.Clean(p)
	if strings.HasPrefix(cleaned, `\\`) || strings.HasPrefix(cleaned, `//`) {
		return "", errors.New("不支持打开远程网络路径")
	}
	return cleaned, nil
}
