package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultURL         = "http://127.0.0.1:17788"
	defaultWidth       = 1280
	defaultHeight      = 820
	defaultWidthRatio  = 0.82
	defaultHeightRatio = 0.86
	defaultWorkMargin  = 32
	minWidth           = 640
	minHeight          = 480
	maxDimension       = 16384
	unsetCoord         = math.MinInt32

	probeInterval = 1500 * time.Millisecond
	probeTimeout  = 1500 * time.Millisecond
	quickTimeout  = 400 * time.Millisecond

	appDirName = "CollieDesktop"
)

// Config stores persisted desktop shell preferences and window placement.
type Config struct {
	URL       string `json:"url"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Maximized bool   `json:"maximized"`
}

// WorkArea describes a monitor's usable work area in virtual-screen coordinates.
type WorkArea struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// ICOEntry describes a single image frame inside a Windows .ico container.
type ICOEntry struct {
	Width  int
	Height int
	Offset uint32
	Size   uint32
	Data   []byte
}

// DefaultConfig returns the initial shell configuration with unset placement.
// Zero width/height indicate that ResolveWindowBounds should pick a size
// proportional to the primary monitor's work area.
func DefaultConfig() Config {
	return Config{
		URL:    defaultURL,
		X:      unsetCoord,
		Y:      unsetCoord,
		Width:  0,
		Height: 0,
	}
}

func appDataRoot() (string, error) {
	if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
		return filepath.Join(base, appDirName), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, appDirName), nil
}

// ConfigPath returns %LOCALAPPDATA%\CollieDesktop\config.json.
func ConfigPath() (string, error) {
	root, err := appDataRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "config.json"), nil
}

// WebViewDataPath returns %LOCALAPPDATA%\CollieDesktop\WebView2.
func WebViewDataPath() (string, error) {
	root, err := appDataRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "WebView2"), nil
}

// ValidateURL accepts only http:// or https:// URLs with a non-empty host.
func ValidateURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("url is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid url %q: %w", trimmed, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported url scheme %q (only http/https allowed)", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("url %q is missing host", trimmed)
	}
	return u.String(), nil
}

func normalizedOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + host + ":" + port, true
}

// SameOrigin reports whether candidateRaw shares scheme, host, and effective port with targetRaw.
func SameOrigin(targetRaw, candidateRaw string) bool {
	a, okA := normalizedOrigin(targetRaw)
	b, okB := normalizedOrigin(candidateRaw)
	return okA && okB && a == b
}

// IsExternalWebURL reports whether raw is an http:// or https:// URL with a non-empty host.
func IsExternalWebURL(raw string) bool {
	_, err := ValidateURL(raw)
	return err == nil
}

// ResolveNewWindowURL determines whether a WebView2 NewWindowRequested URI
// (target="_blank", middle-click, or context-menu open in new tab) should be
// handed to the system default browser. Both same-origin and cross-origin
// valid http/https URLs open in the default browser; empty or non-http(s)
// URIs are blocked.
func ResolveNewWindowURL(raw string) (string, bool) {
	valid, err := ValidateURL(raw)
	if err != nil {
		return "", false
	}
	return valid, true
}

// LoadConfig reads config from path. Missing files return DefaultConfig and nil error.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), fmt.Errorf("parse config %s: %w", path, err)
	}
	if strings.TrimSpace(cfg.URL) == "" {
		cfg.URL = defaultURL
	} else {
		validURL, err := ValidateURL(cfg.URL)
		if err != nil {
			return cfg, err
		}
		cfg.URL = validURL
	}
	if cfg.Width < minWidth || cfg.Width > maxDimension {
		cfg.Width = 0
	}
	if cfg.Height < minHeight || cfg.Height > maxDimension {
		cfg.Height = 0
	}
	return cfg, nil
}

// SaveConfig persists cfg to path atomically via a temporary file in the same directory.
func SaveConfig(path string, cfg Config) error {
	if strings.TrimSpace(cfg.URL) == "" {
		cfg.URL = defaultURL
	} else {
		validURL, err := ValidateURL(cfg.URL)
		if err != nil {
			return err
		}
		cfg.URL = validURL
	}
	if cfg.Width < minWidth || cfg.Width > maxDimension {
		cfg.Width = defaultWidth
	}
	if cfg.Height < minHeight || cfg.Height > maxDimension {
		cfg.Height = defaultHeight
	}
	if cfg.X == unsetCoord || cfg.Y == unsetCoord {
		cfg.X = 0
		cfg.Y = 0
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	return nil
}

// DefaultWindowSize computes an initial comfortable window size from the primary
// monitor's work area (82% width x 86% height with margin), falling back to
// defaultWidth x defaultHeight when monitor metrics are unavailable.
func DefaultWindowSize(monitors []WorkArea) (w, h int32) {
	if len(monitors) == 0 {
		return defaultWidth, defaultHeight
	}
	primary := monitors[0]
	monW := primary.Right - primary.Left
	monH := primary.Bottom - primary.Top
	if monW <= 0 || monH <= 0 {
		return defaultWidth, defaultHeight
	}
	w = int32(math.Round(float64(monW) * defaultWidthRatio))
	h = int32(math.Round(float64(monH) * defaultHeightRatio))
	if w < minWidth {
		w = minWidth
	}
	if h < minHeight {
		h = minHeight
	}
	if monW > minWidth+defaultWorkMargin && w > monW-defaultWorkMargin {
		w = monW - defaultWorkMargin
	}
	if monH > minHeight+defaultWorkMargin && h > monH-defaultWorkMargin {
		h = monH - defaultWorkMargin
	}
	if w > monW {
		w = monW
	}
	if h > monH {
		h = monH
	}
	return w, h
}

// ResolveWindowBounds validates saved window geometry against active monitor work areas.
// Unset or invalid dimensions default to DefaultWindowSize(monitors). If coordinates are
// unset or off-screen (e.g. disconnected secondary monitor), the window is centered on monitors[0].
func ResolveWindowBounds(cfg Config, monitors []WorkArea) (x, y, w, h int32, centered bool) {
	defW, defH := DefaultWindowSize(monitors)
	w = int32(cfg.Width)
	h = int32(cfg.Height)
	if w < minWidth || w > maxDimension {
		w = defW
	}
	if h < minHeight || h > maxDimension {
		h = defH
	}
	if len(monitors) == 0 {
		if cfg.X == unsetCoord || cfg.Y == unsetCoord {
			return 0, 0, w, h, true
		}
		return int32(cfg.X), int32(cfg.Y), w, h, false
	}

	if cfg.X != unsetCoord && cfg.Y != unsetCoord {
		left := int32(cfg.X)
		top := int32(cfg.Y)
		right := left + w
		bottom := top + h
		for _, m := range monitors {
			ix := minInt32(right, m.Right) - maxInt32(left, m.Left)
			iy := minInt32(bottom, m.Bottom) - maxInt32(top, m.Top)
			// Require a reachable portion of the window and a grab-able top edge.
			if ix >= 120 && iy >= 80 && top >= m.Top-24 && top < m.Bottom-40 {
				return left, top, w, h, false
			}
		}
	}

	primary := monitors[0]
	monW := primary.Right - primary.Left
	monH := primary.Bottom - primary.Top
	if monW > 0 && w > monW {
		w = monW
	}
	if monH > 0 && h > monH {
		h = monH
	}
	x = primary.Left + (monW-w)/2
	y = primary.Top + (monH-h)/2
	return x, y, w, h, true
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// ParseICOEntries parses and bounds-checks an ICO file's directory table.
func ParseICOEntries(data []byte) ([]ICOEntry, error) {
	if len(data) < 6 {
		return nil, errors.New("ico data too short")
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || typ != 1 {
		return nil, fmt.Errorf("invalid ico header: reserved=%d type=%d", reserved, typ)
	}
	if count <= 0 {
		return nil, errors.New("ico contains no images")
	}
	dirEnd := 6 + count*16
	if len(data) < dirEnd {
		return nil, errors.New("ico directory truncated")
	}
	entries := make([]ICOEntry, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		if w == 0 {
			w = 256
		}
		h := int(data[off+1])
		if h == 0 {
			h = 256
		}
		size := binary.LittleEndian.Uint32(data[off+8 : off+12])
		imgOffset := binary.LittleEndian.Uint32(data[off+12 : off+16])
		if size == 0 || uint64(imgOffset)+uint64(size) > uint64(len(data)) {
			return nil, fmt.Errorf("ico entry %d out of bounds (offset=%d size=%d len=%d)", i, imgOffset, size, len(data))
		}
		entries = append(entries, ICOEntry{
			Width:  w,
			Height: h,
			Offset: imgOffset,
			Size:   size,
			Data:   data[imgOffset : imgOffset+size],
		})
	}
	return entries, nil
}

// SelectICOEntry picks the best frame for targetPx: exact match first, then the smallest
// frame larger than targetPx, otherwise the largest available frame.
func SelectICOEntry(entries []ICOEntry, targetPx int) (ICOEntry, error) {
	if len(entries) == 0 {
		return ICOEntry{}, errors.New("no ico entries available")
	}
	var bestLarger *ICOEntry
	var largest *ICOEntry
	for i := range entries {
		e := &entries[i]
		if e.Width == targetPx && e.Height == targetPx {
			return *e, nil
		}
		if e.Width >= targetPx && (bestLarger == nil || e.Width < bestLarger.Width) {
			bestLarger = e
		}
		if largest == nil || e.Width > largest.Width {
			largest = e
		}
	}
	if bestLarger != nil {
		return *bestLarger, nil
	}
	return *largest, nil
}

// NewProbeClient builds an HTTP client that reports any HTTP response (including 302/401)
// without following redirects.
func NewProbeClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DisableKeepAlives: true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ProbeURL returns true when targetURL responds with any HTTP status code before ctx/timeout expires.
func ProbeURL(ctx context.Context, targetURL string, client *http.Client) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "CollieDesktop/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// BuildWaitingHTML renders a self-contained Alpine Slate waiting/reconnecting status page.
func BuildWaitingHTML(targetURL, statusText string) string {
	safeURL := html.EscapeString(targetURL)
	if strings.TrimSpace(statusText) == "" {
		statusText = "正在等待本地服务响应…"
	}
	safeStatus := html.EscapeString(statusText)
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Collie</title>
<style>
:root {
  --bg: #fcfcfd;
  --bg-2: #f3f5f8;
  --surface: #ffffff;
  --line: #e3e7ee;
  --fg: #101828;
  --fg-2: #475467;
  --fg-3: #788497;
  --signal: #2859e5;
  --signal-soft: rgba(40, 89, 229, .10);
  --shadow: 0 4px 12px -2px rgba(16, 24, 40, .06), 0 12px 28px -4px rgba(16, 24, 40, .07);
  --sans: "Microsoft YaHei UI", "Segoe UI", -apple-system, BlinkMacSystemFont, sans-serif;
  --mono: "Cascadia Code", "JetBrains Mono", ui-monospace, Consolas, monospace;
  color-scheme: light;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0d1016;
    --bg-2: #12161f;
    --surface: #151a24;
    --line: #212837;
    --fg: #edf0f7;
    --fg-2: #9ba6b9;
    --fg-3: #647086;
    --signal: #6692ff;
    --signal-soft: rgba(102, 146, 255, .15);
    --shadow: 0 4px 14px rgba(0, 0, 0, .42), 0 14px 34px rgba(0, 0, 0, .48);
    color-scheme: dark;
  }
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  height: 100%%;
  background: var(--bg);
  color: var(--fg);
  font-family: var(--sans);
  -webkit-font-smoothing: antialiased;
}
body {
  display: grid;
  place-items: center;
  padding: 24px;
}
.card {
  width: min(440px, 100%%);
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 28px 28px 24px;
  box-shadow: var(--shadow);
}
.head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}
.dot-wrap {
  width: 30px;
  height: 30px;
  border-radius: 9px;
  background: var(--signal-soft);
  display: grid;
  place-items: center;
  flex: 0 0 auto;
}
.dot {
  width: 9px;
  height: 9px;
  border-radius: 50%%;
  background: var(--signal);
  animation: pulse 1.6s ease-in-out infinite;
}
@keyframes pulse {
  0%%, 100%% { transform: scale(.86); opacity: .55; }
  50%% { transform: scale(1.12); opacity: 1; }
}
h1 {
  margin: 0;
  font-size: 17px;
  font-weight: 600;
  letter-spacing: -0.01em;
}
.desc {
  margin: 0 0 16px;
  font-size: 13.5px;
  line-height: 1.6;
  color: var(--fg-2);
}
.endpoint {
  display: flex;
  align-items: center;
  gap: 8px;
  background: var(--bg-2);
  border: 1px solid var(--line);
  border-radius: 8px;
  padding: 9px 12px;
  font-family: var(--mono);
  font-size: 12.5px;
  color: var(--fg);
  word-break: break-all;
}
.meta {
  margin-top: 14px;
  font-size: 12px;
  color: var(--fg-3);
  display: flex;
  align-items: center;
  justify-content: space-between;
}
</style>
</head>
<body>
  <main class="card" role="status" aria-live="polite">
    <div class="head">
      <div class="dot-wrap"><span class="dot"></span></div>
      <h1>正在连接 Collie</h1>
    </div>
    <p class="desc">%s</p>
    <div class="endpoint">%s</div>
    <div class="meta">
      <span>每 1.5 秒自动重连</span>
      <span>关闭窗口将留在系统托盘</span>
    </div>
  </main>
</body>
</html>
`, safeStatus, safeURL)
}
