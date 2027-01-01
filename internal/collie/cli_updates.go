package collie

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var cliUpdateKinds = []string{"codex", "agy", "claude"}

var cliNpmPackages = map[string]string{
	"codex":  "@openai/codex",
	"claude": "@anthropic-ai/claude-code",
}

var codexNpmPlatformPackages = map[string]string{
	"x86_64-unknown-linux-musl":  "@openai/codex-linux-x64",
	"aarch64-unknown-linux-musl": "@openai/codex-linux-arm64",
	"x86_64-apple-darwin":        "@openai/codex-darwin-x64",
	"aarch64-apple-darwin":       "@openai/codex-darwin-arm64",
	"x86_64-pc-windows-msvc":     "@openai/codex-win32-x64",
	"aarch64-pc-windows-msvc":    "@openai/codex-win32-arm64",
}

const (
	defaultCodexRegistryURL  = "https://registry.npmjs.org/@openai/codex/latest"
	defaultClaudeRegistryURL = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"

	cliUpdateCacheTTL        = 6 * time.Hour
	cliUpdateRetryCooldown   = 60 * time.Second
	cliAgyAutoCheckInterval  = 6 * time.Hour
	cliAutoIdleRetryInterval = 5 * time.Minute
	cliAutoInitDelay         = 20 * time.Second
	cliAutoFailBaseBackoff   = 15 * time.Minute
	cliAutoFailMaxBackoff    = 6 * time.Hour
	cliLocalProbeTimeout     = 4 * time.Second
	cliNodeProbeTimeout    = 6 * time.Second
	cliUpstreamTimeout     = 8 * time.Second
	cliUpgradeTimeout      = 5 * time.Minute
	cliVerifyBinTimeout    = 10 * time.Second
	cliNpmPrefixCacheTTL   = 5 * time.Minute
	cliMaxRegistryBytes    = 2 << 20
	cliMaxTarballBytes     = 512 << 20
	cliMaxBinaryBytes      = 1 << 30
	cliMaxUpgradeOutput    = 4096
)

type CLILocalVersion struct {
	Kind           string `json:"kind"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	RawVersion     string `json:"raw_version,omitempty"`
	BinPath        string `json:"bin_path,omitempty"`
	TargetPath     string `json:"target_path,omitempty"`
	TargetTriple   string `json:"target_triple,omitempty"`
	InstallType    string `json:"install_type,omitempty"` // npm_global | volta | agy_self | standalone_binary | launcher_wrapper | homebrew | standalone | missing
	CanAutoUpgrade bool   `json:"can_auto_upgrade"`
	UpgradeReason  string `json:"upgrade_reason,omitempty"`
	RecommendedCmd string `json:"recommended_cmd,omitempty"`
	ProbedAt       int64  `json:"probed_at,omitempty"`
	Error          string `json:"error,omitempty"`
}

type CLILocalVersionsResp struct {
	OS       string                     `json:"os,omitempty"`
	ProbedAt int64                      `json:"probed_at"`
	Items    map[string]CLILocalVersion `json:"items"`
}

type CLIItemView struct {
	CLILocalVersion
	Latest       string `json:"latest,omitempty"`
	LatestSource string `json:"latest_source,omitempty"` // npm | peer
	LatestPeer   string `json:"latest_peer,omitempty"`
	HasUpdate    bool   `json:"has_update"`
	IsRouter     bool   `json:"is_router,omitempty"`
}

type CLIUpstreamStatus struct {
	Kind        string `json:"kind"`
	Latest      string `json:"latest,omitempty"`
	Source      string `json:"source,omitempty"` // npm | peer
	PeerMachine string `json:"peer_machine,omitempty"`
	PeerName    string `json:"peer_name,omitempty"`
	CheckedAt   int64  `json:"checked_at,omitempty"`
	Error       string `json:"error,omitempty"`
}

type CLIMachineStatus struct {
	ID       string                 `json:"id"`
	Name     string                 `json:"name"`
	Local    bool                   `json:"local"`
	Online   bool                   `json:"online"`
	OS       string                 `json:"os,omitempty"`
	Status   string                 `json:"status"` // ok | pending | unsupported | offline | error
	ProbedAt int64                  `json:"probed_at,omitempty"`
	Error    string                 `json:"error,omitempty"`
	Items    map[string]CLIItemView `json:"items"`
}

type CLIOutdatedEntry struct {
	Machine     string `json:"machine"`
	MachineName string `json:"machine_name"`
	Kind        string `json:"kind"`
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Source      string `json:"source,omitempty"`
	PeerName    string `json:"peer_name,omitempty"`
}

type CLIUpdatesSnapshot struct {
	OK            bool                         `json:"ok"`
	CheckedAt     int64                        `json:"checked_at,omitempty"`
	TTLSeconds    int                          `json:"ttl_seconds"`
	Refreshing    bool                         `json:"refreshing"`
	AutoUpgrade   bool                         `json:"auto_upgrade"`
	OutdatedCount int                          `json:"outdated_count"`
	Outdated      []CLIOutdatedEntry           `json:"outdated"`
	Upstream      map[string]CLIUpstreamStatus `json:"upstream"`
	Machines      []CLIMachineStatus           `json:"machines"`
}

type cliLocalUpgradeResult struct {
	OK             bool            `json:"ok"`
	Kind           string          `json:"kind"`
	From           string          `json:"from,omitempty"`
	To             string          `json:"to,omitempty"`
	Changed        bool            `json:"changed"`
	Item           CLILocalVersion `json:"item"`
	Output         string          `json:"output,omitempty"`
	Error          string          `json:"error,omitempty"`
	Busy           bool            `json:"busy,omitempty"`
	ManualOnly     bool            `json:"manual_only,omitempty"`
	RecommendedCmd string          `json:"recommended_cmd,omitempty"`
}

type cliUpstreamCacheEntry struct {
	latest     string
	checkedAt  time.Time
	expiresAt  time.Time
	lastError  string
	refreshing bool
}

type cliMachineCacheEntry struct {
	status     string
	probedAt   time.Time
	expiresAt  time.Time
	lastError  string
	osName     string
	items      map[string]CLILocalVersion
	refreshing bool
}

type cliAutoFailState struct {
	failures  int
	nextTryAt time.Time
	lastErr   string
}

type cliAutoUpgradeReport struct {
	Upgraded         []CLIApplyAllItemResult
	Checked          []CLIApplyAllItemResult
	SkippedBusy      []CLIApplyAllItemResult
	SkippedManual    []CLIApplyAllItemResult
	Failed           []CLIApplyAllItemResult
	SkippedBackoff   int
	SkippedReentrant bool
}

type cliUpdateManager struct {
	s          *Server
	mu         sync.Mutex
	autoPassMu sync.Mutex

	upstream        map[string]cliUpstreamCacheEntry
	machines        map[string]cliMachineCacheEntry
	applying        map[string]bool
	agyLastAutoAt   map[string]time.Time
	autoFailBackoff map[string]cliAutoFailState
	forceNextCheck  bool
	wakeCh          chan struct{}

	npmPrefixAt    time.Time
	npmPrefixVal   string
	npmPrefixFound bool

	// Deterministic seams for tests.
	httpClient            *http.Client
	registryURLs          map[string]string
	nowFn                 func() time.Time
	goos                  string
	goarch                string
	lookupBinFn           func(name, home string) string
	probeCmdFn            func(ctx context.Context, kind, binPath string) (string, error)
	npmPrefixFn           func(ctx context.Context) (string, bool)
	writableDirFn         func(dir string) bool
	runUpgradeFn          func(ctx context.Context, kind string, info CLILocalVersion) (string, error)
	verifyBinFn           func(ctx context.Context, binPath string) (string, error)
	voltaHomeFn           func() string
	voltaBinFn            func(voltaBinDir string) string
	execUpgradeCmdFn      func(ctx context.Context, name string, args ...string) *exec.Cmd
	autoCheckInterval     time.Duration
	autoIdleRetryInterval time.Duration
	autoInitDelay         time.Duration
	agyAutoCheckInterval  time.Duration
}

func (s *Server) cliUpdateMgr() *cliUpdateManager {
	s.cliUpdOnce.Do(func() {
		s.cliUpdater = newCLIUpdateManager(s)
	})
	return s.cliUpdater
}

func newCLIUpdateManager(s *Server) *cliUpdateManager {
	return &cliUpdateManager{
		s:               s,
		upstream:        map[string]cliUpstreamCacheEntry{},
		machines:        map[string]cliMachineCacheEntry{},
		applying:        map[string]bool{},
		agyLastAutoAt:   map[string]time.Time{},
		autoFailBackoff: map[string]cliAutoFailState{},
		wakeCh:          make(chan struct{}, 1),
		registryURLs: map[string]string{
			"codex":  defaultCodexRegistryURL,
			"claude": defaultClaudeRegistryURL,
		},
		nowFn:  time.Now,
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

func (m *cliUpdateManager) homeDir() string {
	if m != nil && m.s != nil {
		return m.s.home
	}
	return ""
}

func (m *cliUpdateManager) voltaHome() string {
	if m != nil && m.voltaHomeFn != nil {
		return strings.TrimSpace(m.voltaHomeFn())
	}
	return strings.TrimSpace(os.Getenv("VOLTA_HOME"))
}

func detectVoltaRoot(binPath, evalPath, voltaHome, goos string) (voltaRoot, voltaBinDir string, ok bool) {
	candidates := []string{strings.TrimSpace(binPath)}
	if ep := strings.TrimSpace(evalPath); ep != "" && ep != candidates[0] {
		candidates = append(candidates, ep)
	}
	vh := strings.TrimSpace(voltaHome)
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if vh != "" {
			var vhRoot, vhBin string
			if goos == "windows" || isWindowsPath(vh) {
				vhRoot = winClean(vh)
				vhBin = winJoin(vhRoot, "bin")
			} else {
				vhRoot = filepath.Clean(vh)
				vhBin = filepath.Join(vhRoot, "bin")
			}
			if sameOrWithinPath(vhBin, p, goos) {
				return vhRoot, vhBin, true
			}
		}
		norm := strings.ReplaceAll(p, `\`, "/")
		low := strings.ToLower(norm)
		for _, mark := range []string{"/.volta/bin/", "/volta/bin/"} {
			if idx := strings.LastIndex(low, mark); idx >= 0 {
				rootRaw := norm[:idx+len(mark)-len("/bin/")]
				binRaw := norm[:idx+len(mark)-1]
				if goos == "windows" || isWindowsPath(p) {
					return winClean(rootRaw), winClean(binRaw), true
				}
				return filepath.Clean(filepath.FromSlash(rootRaw)), filepath.Clean(filepath.FromSlash(binRaw)), true
			}
		}
	}
	return "", "", false
}

func (m *cliUpdateManager) findVoltaBin(voltaBinDir, home string) string {
	if m != nil && m.voltaBinFn != nil {
		return strings.TrimSpace(m.voltaBinFn(voltaBinDir))
	}
	goos := m.hostOS()
	voltaBinDir = strings.TrimSpace(voltaBinDir)
	if voltaBinDir != "" {
		if goos == "windows" || isWindowsPath(voltaBinDir) {
			candidates := []string{
				filepath.Join(voltaBinDir, "volta.exe"),
				filepath.Join(voltaBinDir, "volta.cmd"),
				filepath.Join(voltaBinDir, "volta"),
				filepath.Join(filepath.Dir(voltaBinDir), "volta.exe"),
			}
			if pf := strings.TrimSpace(os.Getenv("ProgramFiles")); pf != "" {
				candidates = append(candidates, filepath.Join(pf, "Volta", "volta.exe"))
			}
			for _, p := range candidates {
				if isFile(p) {
					return p
				}
			}
		} else {
			if p := filepath.Join(voltaBinDir, "volta"); isFile(p) {
				return p
			}
		}
	}
	if p, err := exec.LookPath("volta"); err == nil && p != "" {
		return p
	}
	return m.lookupBin("volta", home)
}

func (m *cliUpdateManager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *cliUpdateManager) hostOS() string {
	if m != nil && m.goos != "" {
		return m.goos
	}
	return runtime.GOOS
}

func (m *cliUpdateManager) hostArch() string {
	if m != nil && m.goarch != "" {
		return m.goarch
	}
	return runtime.GOARCH
}

func (m *cliUpdateManager) lookupBin(name, home string) string {
	if m != nil && m.lookupBinFn != nil {
		return m.lookupBinFn(name, home)
	}
	if m != nil && m.s != nil && m.s.fleet != nil {
		return m.s.fleet.findBin(name, home)
	}
	return findBin(name, home)
}

func (m *cliUpdateManager) dirWritable(dir string) bool {
	if m != nil && m.writableDirFn != nil {
		return m.writableDirFn(dir)
	}
	return isDirWritable(dir)
}

func isDirWritable(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".collie-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (m *cliUpdateManager) npmGlobalPrefix(ctx context.Context) (string, bool) {
	if m != nil && m.npmPrefixFn != nil {
		return m.npmPrefixFn(ctx)
	}
	now := m.now()
	m.mu.Lock()
	if !m.npmPrefixAt.IsZero() && now.Sub(m.npmPrefixAt) < cliNpmPrefixCacheTTL {
		p, ok := m.npmPrefixVal, m.npmPrefixFound
		m.mu.Unlock()
		return p, ok
	}
	m.mu.Unlock()

	npmBin, err := exec.LookPath("npm")
	if err != nil {
		m.mu.Lock()
		m.npmPrefixAt = now
		m.npmPrefixVal = ""
		m.npmPrefixFound = false
		m.mu.Unlock()
		return "", false
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, npmBin, "prefix", "-g")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	prefix := strings.TrimSpace(string(out))
	ok := err == nil && prefix != ""
	m.mu.Lock()
	m.npmPrefixAt = now
	m.npmPrefixVal = prefix
	m.npmPrefixFound = ok
	m.mu.Unlock()
	return prefix, ok
}

func (m *cliUpdateManager) registryClient(timeout time.Duration) *http.Client {
	if m != nil && m.httpClient != nil {
		return m.httpClient
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                  updateProxyFunc,
			ForceAttemptHTTP2:      true,
			MaxResponseHeaderBytes: 64 << 10,
			IdleConnTimeout:        60 * time.Second,
			TLSHandshakeTimeout:    6 * time.Second,
		},
	}
}

func (m *cliUpdateManager) registryURL(kind string) string {
	if m != nil && m.registryURLs != nil {
		if u := strings.TrimSpace(m.registryURLs[kind]); u != "" {
			return u
		}
	}
	switch kind {
	case "codex":
		return defaultCodexRegistryURL
	case "claude":
		return defaultClaudeRegistryURL
	default:
		return ""
	}
}

// ---------------------------------------------------------------- semver

type cliSemver struct {
	major int
	minor int
	patch int
	pre   []string
}

var cliVersionExtractRe = regexp.MustCompile(`(?i)(?:^|[^0-9.])v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)(?:\+[0-9A-Za-z.-]+)?(?:[^0-9.]|$)`)

func extractCLIVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if match := cliVersionExtractRe.FindStringSubmatch(line); len(match) >= 2 {
			if _, ok := parseCLISemver(match[1]); ok {
				return match[1]
			}
		}
	}
	return ""
}

func parseCLISemver(v string) (cliSemver, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	if v == "" {
		return cliSemver{}, false
	}
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return cliSemver{}, false
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" {
			return cliSemver{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return cliSemver{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return cliSemver{}, false
		}
		nums[i] = n
	}
	var preParts []string
	if hasPre {
		if pre == "" {
			return cliSemver{}, false
		}
		preParts = strings.Split(pre, ".")
		for _, tok := range preParts {
			if tok == "" {
				return cliSemver{}, false
			}
			for j := 0; j < len(tok); j++ {
				ch := tok[j]
				if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '-') {
					return cliSemver{}, false
				}
			}
		}
	}
	return cliSemver{major: nums[0], minor: nums[1], patch: nums[2], pre: preParts}, true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareCLISemver(a, b string) (int, bool) {
	pa, okA := parseCLISemver(a)
	pb, okB := parseCLISemver(b)
	if !okA || !okB {
		return 0, false
	}
	switch {
	case pa.major != pb.major:
		if pa.major < pb.major {
			return -1, true
		}
		return 1, true
	case pa.minor != pb.minor:
		if pa.minor < pb.minor {
			return -1, true
		}
		return 1, true
	case pa.patch != pb.patch:
		if pa.patch < pb.patch {
			return -1, true
		}
		return 1, true
	}
	// SemVer 2.0.0: a release has higher precedence than a prerelease.
	if len(pa.pre) == 0 && len(pb.pre) == 0 {
		return 0, true
	}
	if len(pa.pre) == 0 {
		return 1, true
	}
	if len(pb.pre) == 0 {
		return -1, true
	}
	n := min(len(pa.pre), len(pb.pre))
	for i := 0; i < n; i++ {
		ia, ib := pa.pre[i], pb.pre[i]
		if ia == ib {
			continue
		}
		da, db := isAllDigits(ia), isAllDigits(ib)
		switch {
		case da && db:
			na, ea := strconv.ParseUint(ia, 10, 64)
			nb, eb := strconv.ParseUint(ib, 10, 64)
			if ea == nil && eb == nil {
				if na < nb {
					return -1, true
				}
				return 1, true
			}
			if len(ia) != len(ib) {
				if len(ia) < len(ib) {
					return -1, true
				}
				return 1, true
			}
			if ia < ib {
				return -1, true
			}
			return 1, true
		case da:
			return -1, true
		case db:
			return 1, true
		default:
			if ia < ib {
				return -1, true
			}
			return 1, true
		}
	}
	if len(pa.pre) < len(pb.pre) {
		return -1, true
	}
	if len(pa.pre) > len(pb.pre) {
		return 1, true
	}
	return 0, true
}

func isCLIVersionOutdated(have, latest string) bool {
	cmp, ok := compareCLISemver(have, latest)
	return ok && cmp < 0
}

// ---------------------------------------------------------------- local install inspection

var shellExecRe = regexp.MustCompile(`(?m)^\s*exec\s+(?:"([^"]+)"|'([^']+)'|(\S+))`)

func readScriptText(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 64<<10 {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil || len(buf) == 0 {
		return "", false
	}
	check := buf
	if len(check) > 512 {
		check = check[:512]
	}
	if bytes.IndexByte(check, 0) >= 0 {
		return "", false
	}
	return string(buf), true
}

func isShellWrapper(text string) bool {
	firstLine, _, _ := strings.Cut(text, "\n")
	firstLine = strings.TrimSpace(firstLine)
	if !strings.HasPrefix(firstLine, "#!") {
		return false
	}
	shebang := strings.ToLower(firstLine)
	if strings.Contains(shebang, "node") || strings.Contains(shebang, "bun") || strings.Contains(shebang, "deno") {
		return false
	}
	for _, sh := range []string{"/sh", " sh", "/bash", " bash", "/dash", " dash", "/ash", " ash", "/zsh", " zsh"} {
		if strings.Contains(shebang, sh) {
			return true
		}
	}
	return false
}

func parseShellExecTarget(scriptPath, text string) string {
	m := shellExecRe.FindStringSubmatch(text)
	if len(m) < 4 {
		return ""
	}
	target := firstNonEmpty(m[1], firstNonEmpty(m[2], m[3]))
	if target == "" || strings.HasPrefix(target, "$") {
		return ""
	}
	if !filepath.IsAbs(target) && !isWindowsPath(target) {
		target = filepath.Clean(filepath.Join(filepath.Dir(scriptPath), target))
	}
	return target
}

func isHomebrewPath(p string) bool {
	norm := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	return strings.Contains(norm, "/opt/homebrew/") ||
		strings.Contains(norm, "/usr/local/cellar/") ||
		strings.Contains(norm, "/home/linuxbrew/.linuxbrew/")
}

func extractNodeModulesRoot(p, pkg string) (nmDir, prefix string, ok bool) {
	norm := strings.ReplaceAll(p, `\`, "/")
	lowNorm := strings.ToLower(norm)
	needle := "/node_modules/" + strings.ToLower(pkg)
	idx := strings.Index(lowNorm, needle)
	if idx < 0 {
		return "", "", false
	}
	nmDir = filepath.FromSlash(norm[:idx+len("/node_modules")])
	base := norm[:idx]
	if strings.HasSuffix(strings.ToLower(base), "/lib") {
		prefix = filepath.FromSlash(base[:len(base)-len("/lib")])
	} else {
		prefix = filepath.FromSlash(base)
	}
	return nmDir, prefix, true
}

func sameOrWithinPath(base, target, goos string) bool {
	base = strings.TrimSpace(base)
	target = strings.TrimSpace(target)
	if base == "" || target == "" {
		return false
	}
	if goos == "windows" || isWindowsPath(base) || isWindowsPath(target) {
		bc := strings.TrimRight(winClean(base), `\`)
		tc := winClean(target)
		if strings.EqualFold(bc, tc) {
			return true
		}
		return strings.HasPrefix(strings.ToLower(tc), strings.ToLower(bc+`\`))
	}
	bc := filepath.Clean(base)
	tc := filepath.Clean(target)
	if resolved, err := filepath.EvalSymlinks(bc); err == nil {
		bc = filepath.Clean(resolved)
	}
	if resolved, err := filepath.EvalSymlinks(tc); err == nil {
		tc = filepath.Clean(resolved)
	}
	if bc == tc {
		return true
	}
	if bc == string(filepath.Separator) {
		return strings.HasPrefix(tc, bc)
	}
	return strings.HasPrefix(tc, bc+string(filepath.Separator))
}

func npmCmdForPrefix(pkg, detectedPrefix, activePrefix, goos string) string {
	if pkg == "" {
		return ""
	}
	if detectedPrefix != "" && activePrefix != "" && !sameOrWithinPath(activePrefix, detectedPrefix, goos) {
		return fmt.Sprintf("npm i -g --prefix %s %s@latest", detectedPrefix, pkg)
	}
	return fmt.Sprintf("npm i -g %s@latest", pkg)
}

func inferCodexTargetTriple(goos, goarch string) string {
	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return "x86_64-unknown-linux-musl"
		case "arm64":
			return "aarch64-unknown-linux-musl"
		}
	case "darwin":
		switch goarch {
		case "amd64":
			return "x86_64-apple-darwin"
		case "arm64":
			return "aarch64-apple-darwin"
		}
	case "windows":
		switch goarch {
		case "amd64":
			return "x86_64-pc-windows-msvc"
		case "arm64":
			return "aarch64-pc-windows-msvc"
		}
	}
	return ""
}

func isNativeBinaryFile(p string) bool {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [512]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	head := buf[:n]
	if len(head) == 0 {
		return false
	}
	if len(head) >= 2 && head[0] == '#' && head[1] == '!' {
		return false
	}
	if len(head) >= 4 {
		if head[0] == 0x7f && head[1] == 'E' && head[2] == 'L' && head[3] == 'F' {
			return true
		}
		if (head[0] == 0xfe && head[1] == 0xed && head[2] == 0xfa && (head[3] == 0xce || head[3] == 0xcf)) ||
			((head[0] == 0xce || head[0] == 0xcf) && head[1] == 0xfa && head[2] == 0xed && head[3] == 0xfe) ||
			(head[0] == 0xca && head[1] == 0xfe && head[2] == 0xba && head[3] == 0xbe) {
			return true
		}
	}
	if len(head) >= 2 && head[0] == 'M' && head[1] == 'Z' {
		return true
	}
	return bytes.IndexByte(head, 0) >= 0
}

func sameFilePathResolved(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	return ca == cb
}

func readCodexPackageTarget(targetBin string) (string, bool) {
	if strings.TrimSpace(targetBin) == "" {
		return "", false
	}
	binDir := filepath.Dir(targetBin)
	candidates := []string{
		filepath.Join(binDir, "codex-package.json"),
		filepath.Join(filepath.Dir(binDir), "codex-package.json"),
	}
	seen := map[string]bool{}
	for _, metaPath := range candidates {
		cleanMeta := filepath.Clean(metaPath)
		if seen[cleanMeta] {
			continue
		}
		seen[cleanMeta] = true
		data, err := os.ReadFile(cleanMeta)
		if err != nil || len(data) == 0 || len(data) > 64<<10 {
			continue
		}
		var meta struct {
			Target     string `json:"target"`
			Entrypoint string `json:"entrypoint"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			continue
		}
		if ep := strings.TrimSpace(meta.Entrypoint); ep != "" {
			epPath := ep
			if !filepath.IsAbs(epPath) {
				epPath = filepath.Join(filepath.Dir(cleanMeta), filepath.FromSlash(ep))
			}
			if !sameFilePathResolved(epPath, targetBin) {
				continue
			}
		}
		if t := strings.TrimSpace(meta.Target); t != "" {
			return t, true
		}
	}
	return "", false
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func standaloneCodexManualCmd(targetBin, triple, goos string) string {
	if triple == "" {
		return fmt.Sprintf("# 请从 https://github.com/openai/codex/releases 下载匹配架构的 codex 二进制并替换 %s", targetBin)
	}
	if goos == "windows" || strings.Contains(triple, "windows") {
		urlStr := fmt.Sprintf("https://github.com/openai/codex/releases/latest/download/codex-%s.exe.zip", triple)
		return fmt.Sprintf("# 请从 %s 下载解压并替换 %s", urlStr, targetBin)
	}
	urlStr := fmt.Sprintf("https://github.com/openai/codex/releases/latest/download/codex-%s.tar.gz", triple)
	entry := "codex-" + triple
	return fmt.Sprintf(`tmp=$(mktemp) && curl -fsSL %s | tar -xz -O %s > "$tmp" && chmod 0755 "$tmp" && "$tmp" --version && install -m 0755 "$tmp" %s && rm -f "$tmp"`,
		shellSingleQuote(urlStr), shellSingleQuote(entry), shellSingleQuote(targetBin))
}

func splitShellTokens(line string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	inTok := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '#' && !inTok {
			break
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			inTok = true
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' {
			if inTok {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inTok = false
			}
			continue
		}
		cur.WriteByte(ch)
		inTok = true
	}
	if inTok {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

var shellVarExpandRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

func isValidProxyURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func parseShellProxyURL(scriptText string) string {
	vars := map[string]string{}
	exported := map[string]string{}
	for _, rawLine := range strings.Split(scriptText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		tokens := splitShellTokens(line)
		if len(tokens) == 0 {
			continue
		}
		isExport := false
		if tokens[0] == "export" {
			isExport = true
			tokens = tokens[1:]
		}
		for _, tok := range tokens {
			k, v, ok := strings.Cut(tok, "=")
			if !ok {
				if isExport && k != "" {
					if val, exists := vars[k]; exists {
						exported[k] = val
					}
				}
				continue
			}
			if k == "" {
				continue
			}
			expanded := shellVarExpandRe.ReplaceAllStringFunc(v, func(m string) string {
				sub := shellVarExpandRe.FindStringSubmatch(m)
				if len(sub) < 3 {
					return ""
				}
				name := firstNonEmpty(sub[1], sub[2])
				return vars[name]
			})
			vars[k] = expanded
			if isExport {
				exported[k] = expanded
			}
		}
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if val := strings.TrimSpace(exported[key]); isValidProxyURL(val) {
			return val
		}
	}
	return ""
}

func cliDownloadProxyFunc(launcherProxy string) func(*http.Request) (*url.URL, error) {
	var parsedLauncher *url.URL
	if isValidProxyURL(launcherProxy) {
		if u, err := url.Parse(strings.TrimSpace(launcherProxy)); err == nil {
			parsedLauncher = u
		}
	}
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil || isLoopbackHost(req.URL.Host) {
			return nil, nil
		}
		if p, err := http.ProxyFromEnvironment(req); p != nil || err != nil {
			return p, err
		}
		if parsedLauncher != nil {
			return parsedLauncher, nil
		}
		return updateProxyFunc(req)
	}
}

func (m *cliUpdateManager) inspectStandaloneCodexBinary(targetBin string, info *CLILocalVersion) {
	info.TargetPath = targetBin
	triple, found := readCodexPackageTarget(targetBin)
	if !found || triple == "" {
		triple = inferCodexTargetTriple(m.hostOS(), m.hostArch())
	}
	info.TargetTriple = triple
	info.InstallType = "standalone_binary"
	info.RecommendedCmd = standaloneCodexManualCmd(targetBin, triple, m.hostOS())
	if _, supported := codexNpmPlatformPackages[triple]; !supported {
		info.CanAutoUpgrade = false
		if triple == "" {
			info.UpgradeReason = fmt.Sprintf("无法识别独立 codex 二进制（%s）的目标架构，已降级为手动升级", targetBin)
		} else {
			info.UpgradeReason = fmt.Sprintf("暂不支持自动升级目标架构 %s（%s），请使用推荐命令手动替换", triple, targetBin)
		}
		return
	}
	targetDir := filepath.Dir(targetBin)
	if !m.dirWritable(targetDir) {
		info.CanAutoUpgrade = false
		info.UpgradeReason = fmt.Sprintf("独立 codex 目标目录不可写（%s），请使用推荐命令手动替换 %s", targetDir, targetBin)
		return
	}
	info.CanAutoUpgrade = true
	info.UpgradeReason = ""
}

func (m *cliUpdateManager) inspectCLIInstall(ctx context.Context, kind, binPath string, info *CLILocalVersion) {
	goos := m.hostOS()
	info.BinPath = binPath
	evalPath := binPath
	if r, err := filepath.EvalSymlinks(binPath); err == nil && r != "" {
		evalPath = r
	}
	info.TargetPath = evalPath

	scriptText, isText := readScriptText(binPath)
	if !isText && evalPath != binPath {
		scriptText, isText = readScriptText(evalPath)
	}
	shellWrap := isText && isShellWrapper(scriptText)
	wrapperTarget := ""
	if shellWrap {
		wrapperTarget = parseShellExecTarget(binPath, scriptText)
		if wrapperTarget != "" {
			info.TargetPath = wrapperTarget
		}
	}

	if kind == "agy" {
		info.RecommendedCmd = "agy update"
		if shellWrap && wrapperTarget == "" {
			info.InstallType = "launcher_wrapper"
			info.CanAutoUpgrade = false
			info.UpgradeReason = fmt.Sprintf("检测到自定义启动脚本封装（%s），无法确认目标路径，请手动执行 agy update", binPath)
			return
		}
		target := evalPath
		if shellWrap && wrapperTarget != "" {
			target = wrapperTarget
			if r, err := filepath.EvalSymlinks(target); err == nil && r != "" {
				target = r
			}
			info.TargetPath = target
		}
		targetDir := filepath.Dir(target)
		if isHomebrewPath(target) || isHomebrewPath(binPath) {
			info.InstallType = "homebrew"
			info.CanAutoUpgrade = false
			info.UpgradeReason = "由 Homebrew 托管，请手动执行 brew upgrade agy"
			info.RecommendedCmd = "brew upgrade agy"
			return
		}
		if m.dirWritable(targetDir) {
			info.InstallType = "agy_self"
			info.CanAutoUpgrade = true
			return
		}
		if shellWrap {
			info.InstallType = "launcher_wrapper"
			info.UpgradeReason = fmt.Sprintf("检测到启动脚本封装，且目标目录不可写（%s），请手动升级", targetDir)
		} else {
			info.InstallType = "standalone"
			info.UpgradeReason = fmt.Sprintf("安装目录不可写（%s），请手动升级", targetDir)
		}
		info.CanAutoUpgrade = false
		return
	}

	pkg := cliNpmPackages[kind]
	if isHomebrewPath(evalPath) || isHomebrewPath(binPath) {
		info.InstallType = "homebrew"
		info.CanAutoUpgrade = false
		info.UpgradeReason = "由 Homebrew 托管，请手动执行推荐命令升级"
		info.RecommendedCmd = "brew upgrade " + kind
		return
	}

	if voltaRoot, voltaBinDir, isVolta := detectVoltaRoot(binPath, evalPath, m.voltaHome(), goos); isVolta {
		info.InstallType = "volta"
		info.RecommendedCmd = "volta install " + pkg + "@latest"
		voltaBin := m.findVoltaBin(voltaBinDir, m.homeDir())
		if voltaBin == "" {
			info.CanAutoUpgrade = false
			info.UpgradeReason = "检测到 Volta 托管安装，但未找到可用的 volta 命令，请手动执行推荐命令升级"
			return
		}
		toolsDir := filepath.Join(voltaRoot, "tools")
		if goos == "windows" || isWindowsPath(voltaRoot) {
			toolsDir = winJoin(voltaRoot, "tools")
		}
		badDir := ""
		switch {
		case !m.dirWritable(voltaRoot):
			badDir = voltaRoot
		case !m.dirWritable(voltaBinDir):
			badDir = voltaBinDir
		default:
			if st, err := os.Stat(toolsDir); err == nil && st.IsDir() && !m.dirWritable(toolsDir) {
				badDir = toolsDir
			}
		}
		if badDir != "" {
			info.CanAutoUpgrade = false
			info.UpgradeReason = fmt.Sprintf("Volta 目录不可写（%s），请手动执行推荐命令升级", badDir)
			return
		}
		info.CanAutoUpgrade = true
		info.UpgradeReason = ""
		return
	}

	if shellWrap {
		if kind == "codex" && wrapperTarget != "" {
			resolvedTarget := wrapperTarget
			if r, err := filepath.EvalSymlinks(resolvedTarget); err == nil && r != "" {
				resolvedTarget = r
			}
			info.TargetPath = resolvedTarget
			if isHomebrewPath(resolvedTarget) || isHomebrewPath(binPath) {
				info.InstallType = "homebrew"
				info.CanAutoUpgrade = false
				info.UpgradeReason = "由 Homebrew 托管，请手动执行推荐命令升级"
				info.RecommendedCmd = "brew upgrade codex"
				return
			}
			if _, _, inNM := extractNodeModulesRoot(resolvedTarget, pkg); !inNM && isNativeBinaryFile(resolvedTarget) {
				m.inspectStandaloneCodexBinary(resolvedTarget, info)
				return
			}
		}
		info.InstallType = "launcher_wrapper"
		info.CanAutoUpgrade = false
		detectedPrefix := ""
		if wrapperTarget != "" {
			if _, pfx, ok := extractNodeModulesRoot(wrapperTarget, pkg); ok {
				detectedPrefix = pfx
			}
			info.UpgradeReason = fmt.Sprintf("检测到自定义启动脚本封装（目标：%s），为避免覆盖脚本或装错目录，已降级为仅展示推荐命令", wrapperTarget)
		} else {
			info.UpgradeReason = fmt.Sprintf("检测到自定义启动脚本封装（%s），为避免覆盖脚本或装错目录，已降级为仅展示推荐命令", binPath)
		}
		activePrefix, _ := m.npmGlobalPrefix(ctx)
		if detectedPrefix != "" {
			info.RecommendedCmd = npmCmdForPrefix(pkg, detectedPrefix, activePrefix, goos)
		} else {
			info.RecommendedCmd = "npm i -g " + pkg + "@latest"
		}
		return
	}

	if isHomebrewPath(evalPath) || isHomebrewPath(binPath) {
		info.InstallType = "homebrew"
		info.CanAutoUpgrade = false
		info.UpgradeReason = "由 Homebrew 托管，请手动执行推荐命令升级"
		info.RecommendedCmd = "brew upgrade " + kind
		return
	}

	// Check standard npm global installation: Unix symlink into node_modules or Windows .cmd/.bat/.ps1 shim.
	var nmDir, detectedPrefix string
	isNpmInstall := false
	if d, p, ok := extractNodeModulesRoot(evalPath, pkg); ok {
		nmDir, detectedPrefix, isNpmInstall = d, p, true
	} else if d, p, ok := extractNodeModulesRoot(binPath, pkg); ok {
		nmDir, detectedPrefix, isNpmInstall = d, p, true
	} else if isText {
		ext := strings.ToLower(filepath.Ext(binPath))
		lowText := strings.ToLower(strings.ReplaceAll(scriptText, `\`, "/"))
		if (ext == ".cmd" || ext == ".bat" || ext == ".ps1" || strings.HasPrefix(strings.ToLower(scriptText), "#!")) &&
			strings.Contains(lowText, "node_modules/"+strings.ToLower(pkg)) {
			isNpmInstall = true
			detectedPrefix = filepath.Dir(binPath)
			nmDir = filepath.Join(detectedPrefix, "node_modules")
		}
	}

	if isNpmInstall {
		info.InstallType = "npm_global"
		activePrefix, hasNpm := m.npmGlobalPrefix(ctx)
		info.RecommendedCmd = npmCmdForPrefix(pkg, detectedPrefix, activePrefix, goos)
		if !hasNpm {
			info.CanAutoUpgrade = false
			info.UpgradeReason = "未找到可用的 npm 命令，请手动执行推荐命令升级"
			return
		}
		if !sameOrWithinPath(activePrefix, binPath, goos) && !sameOrWithinPath(activePrefix, evalPath, goos) && !sameOrWithinPath(activePrefix, detectedPrefix, goos) {
			info.CanAutoUpgrade = false
			info.UpgradeReason = fmt.Sprintf("安装路径与当前 npm prefix -g（%s）不一致，为避免装错目录已降级为手动升级", activePrefix)
			return
		}
		if !m.dirWritable(nmDir) {
			info.CanAutoUpgrade = false
			info.UpgradeReason = fmt.Sprintf("npm 全局目录不可写（%s），请手动执行推荐命令升级", nmDir)
			return
		}
		info.CanAutoUpgrade = true
		return
	}

	if kind == "codex" && isNativeBinaryFile(evalPath) {
		m.inspectStandaloneCodexBinary(evalPath, info)
		return
	}

	info.InstallType = "standalone"
	info.CanAutoUpgrade = false
	if kind == "claude" {
		info.RecommendedCmd = "claude update"
		info.UpgradeReason = "检测到独立安装形态，为避免装错目录已降级为仅展示推荐命令"
	} else {
		info.RecommendedCmd = "npm i -g " + pkg + "@latest"
		info.UpgradeReason = "检测到独立二进制安装（非标准 npm 全局目录），为避免装错目录已降级为仅展示推荐命令"
	}
}

func (m *cliUpdateManager) runVersionProbe(ctx context.Context, kind, binPath string) (string, error) {
	if m != nil && m.probeCmdFn != nil {
		return m.probeCmdFn(ctx, kind, binPath)
	}
	pctx, cancel := context.WithTimeout(ctx, cliLocalProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, binPath, "--version")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stdin = nil
	if kind == "agy" {
		cmd.Env = agyProbeEnv()
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (m *cliUpdateManager) probeSingleLocalCLI(ctx context.Context, kind, home string) CLILocalVersion {
	now := m.now().UnixMilli()
	info := CLILocalVersion{
		Kind:     kind,
		ProbedAt: now,
	}
	binPath := m.lookupBin(kind, home)
	if binPath == "" {
		info.Installed = false
		info.InstallType = "missing"
		return info
	}
	info.Installed = true
	m.inspectCLIInstall(ctx, kind, binPath, &info)
	raw, err := m.runVersionProbe(ctx, kind, binPath)
	info.RawVersion = truncateCLIOutput(raw, 240)
	if ver := extractCLIVersion(raw); ver != "" {
		info.Version = ver
	}
	if err != nil && info.Version == "" {
		info.Error = truncateCLIOutput(err.Error(), 180)
	}
	return info
}

func (m *cliUpdateManager) probeLocalCLIVersions(ctx context.Context, home string) CLILocalVersionsResp {
	items := make(map[string]CLILocalVersion, len(cliUpdateKinds))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, kind := range cliUpdateKinds {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			res := m.probeSingleLocalCLI(ctx, k, home)
			mu.Lock()
			items[k] = res
			mu.Unlock()
		}(kind)
	}
	wg.Wait()
	return CLILocalVersionsResp{
		OS:       m.hostOS() + "/" + m.hostArch(),
		ProbedAt: m.now().UnixMilli(),
		Items:    items,
	}
}

func truncateCLIOutput(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}

// ---------------------------------------------------------------- upgrade execution

func agyUpgradeEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+3)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "DISPLAY", "WAYLAND_DISPLAY", "BROWSER", "NO_BROWSER", "NO_OPEN_BROWSER",
			"SSH_CLIENT", "SSH_TTY", "SSH_CONNECTION", "AGY_CLI_DISABLE_AUTO_UPDATE":
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "NO_OPEN_BROWSER=1", "NO_BROWSER=1", "BROWSER=false")
	return out
}

func (m *cliUpdateManager) verifyStagedBinary(ctx context.Context, binPath string) (string, error) {
	if m != nil && m.verifyBinFn != nil {
		return m.verifyBinFn(ctx, binPath)
	}
	vctx, cancel := context.WithTimeout(ctx, cliVerifyBinTimeout)
	defer cancel()
	cmd := exec.CommandContext(vctx, binPath, "--version")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func parseNpmDistChecksum(integrity, shasum string) (alg string, h hash.Hash, expected []byte, err error) {
	bestRank := 0
	for _, tok := range strings.Fields(integrity) {
		name, b64, ok := strings.Cut(tok, "-")
		if !ok {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		rank := 0
		var mk func() hash.Hash
		switch name {
		case "sha512":
			rank, mk = 3, sha512.New
		case "sha384":
			rank, mk = 2, sha512.New384
		case "sha256":
			rank, mk = 1, sha256.New
		default:
			continue
		}
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if decErr != nil || len(decoded) == 0 {
			continue
		}
		if rank > bestRank {
			tmp := mk()
			if len(decoded) != tmp.Size() {
				continue
			}
			bestRank = rank
			alg = name
			h = tmp
			expected = decoded
		}
	}
	if h != nil {
		return alg, h, expected, nil
	}
	sumHex := strings.ToLower(strings.TrimSpace(shasum))
	if len(sumHex) == sha1.Size*2 {
		decoded, decErr := hex.DecodeString(sumHex)
		if decErr == nil && len(decoded) == sha1.Size {
			return "sha1", sha1.New(), decoded, nil
		}
	}
	return "", nil, nil, errors.New("npm 元数据缺少有效的完整性校验摘要（integrity/shasum）")
}

func codexRegistryBaseURL(endpoint string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid codex registry URL %q", endpoint)
	}
	p := strings.TrimSuffix(u.Path, "/@openai/codex/latest")
	if p == u.Path {
		p = ""
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(p, "/"), nil
}

func resolveCodexPlatformMetaURL(registryBase, platformPkg, spec, expectedVer string) string {
	spec = strings.TrimSpace(spec)
	if strings.HasPrefix(spec, "npm:") {
		alias := strings.TrimPrefix(spec, "npm:")
		if idx := strings.LastIndexByte(alias, '@'); idx > 0 {
			aliasPkg := alias[:idx]
			aliasVer := strings.TrimSpace(alias[idx+1:])
			if aliasPkg != "" && aliasVer != "" {
				return registryBase + "/" + aliasPkg + "/" + aliasVer
			}
		}
	}
	if spec != "" {
		cleanVer := strings.TrimLeft(spec, "^~=")
		if extractCLIVersion(cleanVer) != "" {
			return registryBase + "/" + platformPkg + "/" + cleanVer
		}
	}
	return registryBase + "/" + platformPkg + "/" + expectedVer
}

func matchCodexTarEntry(name, triple string) bool {
	cleaned := path.Clean(strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "./"))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return false
	}
	isWin := strings.Contains(triple, "windows")
	binName := "codex"
	entryTripleName := "codex-" + triple
	if isWin {
		binName = "codex.exe"
		entryTripleName += ".exe"
	}
	if cleaned == "package/vendor/"+triple+"/bin/"+binName ||
		strings.HasSuffix(cleaned, "/vendor/"+triple+"/bin/"+binName) ||
		cleaned == triple+"/bin/"+binName ||
		cleaned == entryTripleName ||
		cleaned == "bin/"+binName ||
		cleaned == binName {
		return true
	}
	return false
}

func (m *cliUpdateManager) downloadClient(launcherProxy string) *http.Client {
	if m != nil && m.httpClient != nil {
		return m.httpClient
	}
	return &http.Client{
		Timeout: 0,
		Transport: &http.Transport{
			Proxy:                  cliDownloadProxyFunc(launcherProxy),
			ForceAttemptHTTP2:      true,
			MaxResponseHeaderBytes: 64 << 10,
			IdleConnTimeout:        60 * time.Second,
			TLSHandshakeTimeout:    10 * time.Second,
		},
	}
}

func (m *cliUpdateManager) fetchJSON(ctx context.Context, client *http.Client, endpoint string, maxBytes int64, dst any) error {
	rctx, cancel := context.WithTimeout(ctx, cliUpstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Collie/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func (m *cliUpdateManager) upgradeStandaloneCodexBinary(ctx context.Context, info CLILocalVersion) (string, error) {
	targetBin := strings.TrimSpace(info.TargetPath)
	if targetBin == "" {
		return "", errors.New("缺少独立 codex 目标二进制路径")
	}
	st, err := os.Stat(targetBin)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("目标二进制不存在或不是普通文件：%s", targetBin)
	}
	targetDir := filepath.Dir(targetBin)
	if !m.dirWritable(targetDir) {
		return "", fmt.Errorf("目标目录不可写：%s", targetDir)
	}

	triple := strings.TrimSpace(info.TargetTriple)
	if triple == "" {
		if t, found := readCodexPackageTarget(targetBin); found {
			triple = t
		} else {
			triple = inferCodexTargetTriple(m.hostOS(), m.hostArch())
		}
	}
	platformPkg, supported := codexNpmPlatformPackages[triple]
	if !supported {
		return "", fmt.Errorf("暂不支持自动升级目标架构 %s", firstNonEmpty(triple, "unknown"))
	}

	launcherProxy := ""
	if info.BinPath != "" && !sameFilePathResolved(info.BinPath, targetBin) {
		if scriptText, ok := readScriptText(info.BinPath); ok {
			launcherProxy = parseShellProxyURL(scriptText)
		}
	}
	client := m.downloadClient(launcherProxy)

	codexLatestURL := m.registryURL("codex")
	baseURL, err := codexRegistryBaseURL(codexLatestURL)
	if err != nil {
		return "", err
	}
	var rootMeta struct {
		Version              string            `json:"version"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
	}
	if err := m.fetchJSON(ctx, client, codexLatestURL, cliMaxRegistryBytes, &rootMeta); err != nil {
		return "", fmt.Errorf("读取 @openai/codex 元数据失败：%w", err)
	}
	expectedVer := extractCLIVersion(rootMeta.Version)
	if expectedVer == "" {
		return "", fmt.Errorf("无效的上游版本号：%q", rootMeta.Version)
	}

	platMetaURL := resolveCodexPlatformMetaURL(baseURL, platformPkg, rootMeta.OptionalDependencies[platformPkg], expectedVer)
	var platMeta struct {
		Version string `json:"version"`
		Dist    struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
			Shasum    string `json:"shasum"`
		} `json:"dist"`
	}
	if err := m.fetchJSON(ctx, client, platMetaURL, cliMaxRegistryBytes, &platMeta); err != nil {
		return "", fmt.Errorf("读取平台包 %s 元数据失败：%w", platformPkg, err)
	}
	tarballURL := strings.TrimSpace(platMeta.Dist.Tarball)
	if err := validateDownloadURL(tarballURL, false); err != nil {
		return "", fmt.Errorf("平台包下载地址无效：%w", err)
	}
	alg, hasher, expectedHash, err := parseNpmDistChecksum(platMeta.Dist.Integrity, platMeta.Dist.Shasum)
	if err != nil {
		return "", err
	}

	// Stream tarball directly to disk inside targetDir while hashing (avoid full-archive RAM buffering).
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarballURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Collie/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载 codex 压缩包失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载 codex 压缩包返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > cliMaxTarballBytes {
		return "", fmt.Errorf("codex 压缩包体积超出上限（%d bytes）", resp.ContentLength)
	}

	tgzFile, err := os.CreateTemp(targetDir, ".codex-pkg-*.tgz")
	if err != nil {
		return "", fmt.Errorf("创建临时下载文件失败：%w", err)
	}
	tgzPath := tgzFile.Name()
	tgzRemoved := false
	removeTgz := func() {
		if !tgzRemoved {
			tgzRemoved = true
			_ = os.Remove(tgzPath)
		}
	}
	defer removeTgz()

	written, err := io.Copy(io.MultiWriter(tgzFile, hasher), io.LimitReader(resp.Body, cliMaxTarballBytes+1))
	closeErr := tgzFile.Close()
	if err != nil {
		return "", fmt.Errorf("写入 codex 压缩包失败：%w", err)
	}
	if closeErr != nil {
		return "", fmt.Errorf("关闭临时压缩包失败：%w", closeErr)
	}
	if written > cliMaxTarballBytes {
		return "", errors.New("codex 压缩包体积超出上限")
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		return "", fmt.Errorf("codex 压缩包下载不完整（%d/%d bytes）", written, resp.ContentLength)
	}
	if subtle.ConstantTimeCompare(hasher.Sum(nil), expectedHash) != 1 {
		return "", fmt.Errorf("codex 压缩包 %s 校验失败，已中止替换", alg)
	}

	// Extract only the matching codex regular binary into a same-dir temp file.
	rf, err := os.Open(tgzPath)
	if err != nil {
		return "", err
	}
	gz, err := gzip.NewReader(rf)
	if err != nil {
		_ = rf.Close()
		return "", fmt.Errorf("解压 codex gzip 失败：%w", err)
	}
	tr := tar.NewReader(gz)

	tmpPattern := ".codex-upgrade-*"
	if strings.Contains(triple, "windows") {
		tmpPattern = ".codex-upgrade-*.exe"
	}
	var (
		tmpBinPath string
		foundBin   bool
		swapped    bool
	)
	defer func() {
		if !swapped && tmpBinPath != "" {
			_ = os.Remove(tmpBinPath)
		}
	}()

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = gz.Close()
			_ = rf.Close()
			return "", fmt.Errorf("解析 codex tar 失败：%w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if !matchCodexTarEntry(hdr.Name, triple) {
			continue
		}
		tmpBin, err := os.CreateTemp(targetDir, tmpPattern)
		if err != nil {
			_ = gz.Close()
			_ = rf.Close()
			return "", fmt.Errorf("创建临时二进制失败：%w", err)
		}
		tmpBinPath = tmpBin.Name()
		n, copyErr := io.Copy(tmpBin, io.LimitReader(tr, cliMaxBinaryBytes+1))
		chmodErr := tmpBin.Chmod(0o755)
		syncErr := tmpBin.Sync()
		closeErr := tmpBin.Close()
		if copyErr != nil || chmodErr != nil || syncErr != nil || closeErr != nil {
			_ = gz.Close()
			_ = rf.Close()
			if copyErr != nil {
				return "", fmt.Errorf("解压 codex 二进制失败：%w", copyErr)
			}
			if chmodErr != nil {
				return "", fmt.Errorf("设置临时二进制权限失败：%w", chmodErr)
			}
			if syncErr != nil {
				return "", fmt.Errorf("刷盘临时二进制失败：%w", syncErr)
			}
			return "", fmt.Errorf("关闭临时二进制失败：%w", closeErr)
		}
		if n == 0 || n > cliMaxBinaryBytes {
			_ = gz.Close()
			_ = rf.Close()
			return "", fmt.Errorf("解压的 codex 二进制大小异常（%d bytes）", n)
		}
		foundBin = true
		break
	}
	_ = gz.Close()
	_ = rf.Close()
	removeTgz()

	if !foundBin {
		return "", fmt.Errorf("压缩包中未找到目标 %s 的 codex 二进制", triple)
	}

	// Smoke-test the extracted binary before atomically replacing targetBin.
	verOut, err := m.verifyStagedBinary(ctx, tmpBinPath)
	if err != nil {
		return "", fmt.Errorf("新二进制试跑 --version 失败，已保留原版本：%w（%s）", err, truncateCLIOutput(verOut, 180))
	}
	gotVer := extractCLIVersion(verOut)
	if gotVer == "" {
		return "", fmt.Errorf("新二进制 --version 未返回有效版本号，已保留原版本：%s", truncateCLIOutput(verOut, 180))
	}
	if cmp, ok := compareCLISemver(gotVer, expectedVer); !ok || cmp != 0 {
		return "", fmt.Errorf("新二进制版本 %s 与预期 %s 不一致，已保留原版本", gotVer, expectedVer)
	}

	if err := os.Rename(tmpBinPath, targetBin); err != nil {
		return "", fmt.Errorf("原子替换 %s 失败：%w", targetBin, err)
	}
	swapped = true
	return fmt.Sprintf("verified %s (%s) via %s -> atomically replaced %s with %s", platformPkg, triple, alg, targetBin, gotVer), nil
}

func (m *cliUpdateManager) runLocalUpgradeCmd(ctx context.Context, kind string, info CLILocalVersion, home string) (string, error) {
	if m != nil && m.runUpgradeFn != nil {
		return m.runUpgradeFn(ctx, kind, info)
	}
	uctx, cancel := context.WithTimeout(ctx, cliUpgradeTimeout)
	defer cancel()
	if kind == "codex" && info.InstallType == "standalone_binary" {
		out, err := m.upgradeStandaloneCodexBinary(uctx, info)
		return truncateCLIOutput(out, cliMaxUpgradeOutput), err
	}
	makeCmd := exec.CommandContext
	if m != nil && m.execUpgradeCmdFn != nil {
		makeCmd = m.execUpgradeCmdFn
	}
	var cmd *exec.Cmd
	switch kind {
	case "agy":
		if info.BinPath == "" {
			return "", errors.New("未找到 agy 可执行文件")
		}
		cmd = makeCmd(uctx, info.BinPath, "update")
		cmd.Env = agyUpgradeEnv()
	case "codex", "claude":
		pkg := cliNpmPackages[kind]
		if info.InstallType == "volta" {
			_, voltaBinDir, _ := detectVoltaRoot(info.BinPath, info.TargetPath, m.voltaHome(), m.hostOS())
			voltaBin := m.findVoltaBin(voltaBinDir, home)
			if voltaBin == "" {
				return "", errors.New("未找到 volta 命令")
			}
			cmd = makeCmd(uctx, voltaBin, "install", pkg+"@latest")
		} else {
			npmBin, err := exec.LookPath("npm")
			if err != nil {
				return "", errors.New("未找到 npm 命令")
			}
			cmd = makeCmd(uctx, npmBin, "install", "-g", pkg+"@latest")
		}
	default:
		return "", fmt.Errorf("不支持升级 %s", kind)
	}
	if home != "" {
		cmd.Dir = home
	}
	hideCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = nil
	applySystemProxyEnv(cmd)
	out, err := cmd.CombinedOutput()
	return truncateCLIOutput(string(out), cliMaxUpgradeOutput), err
}

func (s *Server) executeLocalCLIUpgrade(ctx context.Context, kind string) (int, cliLocalUpgradeResult) {
	canon := kinds[kind]
	res := cliLocalUpgradeResult{Kind: canon}
	if canon == "" {
		res.Error = "未知智能体类型"
		return http.StatusBadRequest, res
	}
	if s.engines != nil && s.engines.ActiveWorkCountForKind(canon) > 0 {
		res.Busy = true
		res.Error = fmt.Sprintf("本机存在活跃的 %s 引擎会话，请等待任务空闲后再升级", firstNonEmpty(agentNames[canon], canon))
		return http.StatusConflict, res
	}
	m := s.cliUpdateMgr()
	info := m.probeSingleLocalCLI(ctx, canon, s.home)
	res.Item = info
	res.From = info.Version
	if !info.Installed {
		res.Error = fmt.Sprintf("本机未安装 %s", firstNonEmpty(agentNames[canon], canon))
		return http.StatusBadRequest, res
	}
	if !info.CanAutoUpgrade {
		res.ManualOnly = true
		res.RecommendedCmd = info.RecommendedCmd
		res.Error = firstNonEmpty(info.UpgradeReason, "当前安装方式不支持自动升级，请使用推荐命令手动升级")
		return http.StatusBadRequest, res
	}
	out, err := m.runLocalUpgradeCmd(ctx, canon, info, s.home)
	res.Output = out
	if err != nil {
		res.Error = fmt.Sprintf("升级失败：%v", err)
		if out != "" {
			res.Error += "（" + truncateCLIOutput(out, 240) + "）"
		}
		return http.StatusBadGateway, res
	}
	// Clear cached binary/model lookup so the fresh version takes effect immediately.
	s.invalidateLocalModelCache(canon)
	after := m.probeSingleLocalCLI(ctx, canon, s.home)
	res.OK = true
	res.Item = after
	res.To = after.Version
	res.Changed = after.Version != "" && after.Version != info.Version
	return http.StatusOK, res
}

// ---------------------------------------------------------------- upstream & remote probing

func (m *cliUpdateManager) fetchUpstreamKind(ctx context.Context, kind string) (string, error) {
	endpoint := m.registryURL(kind)
	if endpoint == "" {
		return "", fmt.Errorf("no upstream registry configured for %s", kind)
	}
	reqCtx, cancel := context.WithTimeout(ctx, cliUpstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Collie/"+version)
	resp, err := m.registryClient(cliUpstreamTimeout).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cliMaxRegistryBytes))
	if err != nil {
		return "", err
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", err
	}
	ver := extractCLIVersion(payload.Version)
	if ver == "" {
		return "", fmt.Errorf("invalid version %q", payload.Version)
	}
	return ver, nil
}

func (m *cliUpdateManager) refreshUpstreamKind(ctx context.Context, kind string) {
	ver, err := m.fetchUpstreamKind(ctx, kind)
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.upstream[kind]
	cur.refreshing = false
	cur.checkedAt = now
	if err != nil {
		cur.lastError = err.Error()
		cur.expiresAt = now.Add(cliUpdateRetryCooldown)
	} else {
		cur.latest = ver
		cur.lastError = ""
		cur.expiresAt = now.Add(cliUpdateCacheTTL)
	}
	m.upstream[kind] = cur
}

func (m *cliUpdateManager) refreshMachine(ctx context.Context, machineID string) {
	norm := normalizeRoutedMachine(machineID)
	now := m.now()
	if norm == "" {
		home := ""
		if m.s != nil {
			home = m.s.home
		}
		resp := m.probeLocalCLIVersions(ctx, home)
		m.mu.Lock()
		m.machines[""] = cliMachineCacheEntry{
			status:     "ok",
			probedAt:   now,
			expiresAt:  now.Add(cliUpdateCacheTTL),
			osName:     resp.OS,
			items:      resp.Items,
			refreshing: false,
		}
		m.mu.Unlock()
		return
	}
	if m.s == nil || m.s.fleet == nil {
		return
	}
	client, err := m.s.fleet.Client(norm)
	if err != nil {
		m.mu.Lock()
		cur := m.machines[norm]
		cur.status = "offline"
		cur.lastError = ""
		cur.refreshing = false
		cur.expiresAt = now.Add(cliUpdateRetryCooldown)
		m.machines[norm] = cur
		m.mu.Unlock()
		return
	}
	pctx, cancel := context.WithTimeout(ctx, cliNodeProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://node/api/cli/local-versions", nil)
	if err != nil {
		m.markMachineProbeError(norm, now, err.Error())
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		m.markMachineProbeError(norm, now, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		m.mu.Lock()
		m.machines[norm] = cliMachineCacheEntry{
			status:     "unsupported",
			probedAt:   now,
			expiresAt:  now.Add(cliUpdateCacheTTL),
			items:      map[string]CLILocalVersion{},
			refreshing: false,
		}
		m.mu.Unlock()
		return
	}
	if resp.StatusCode != http.StatusOK {
		m.markMachineProbeError(norm, now, fmt.Sprintf("HTTP %d", resp.StatusCode))
		return
	}
	var decoded CLILocalVersionsResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&decoded); err != nil {
		m.markMachineProbeError(norm, now, err.Error())
		return
	}
	if decoded.Items == nil {
		decoded.Items = map[string]CLILocalVersion{}
	}
	m.mu.Lock()
	m.machines[norm] = cliMachineCacheEntry{
		status:     "ok",
		probedAt:   now,
		expiresAt:  now.Add(cliUpdateCacheTTL),
		osName:     decoded.OS,
		items:      decoded.Items,
		refreshing: false,
	}
	m.mu.Unlock()
}

func (m *cliUpdateManager) markMachineProbeError(machineID string, now time.Time, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.machines[machineID]
	cur.refreshing = false
	cur.lastError = errMsg
	if cur.status == "" || cur.status == "pending" || cur.status == "offline" {
		cur.status = "error"
	}
	cur.expiresAt = now.Add(cliUpdateRetryCooldown)
	m.machines[machineID] = cur
}

func (m *cliUpdateManager) updateCachedMachineItem(machineID string, item CLILocalVersion) {
	norm := normalizeRoutedMachine(machineID)
	now := m.now()
	m.mu.Lock()
	cur := m.machines[norm]
	if cur.items == nil {
		cur.items = map[string]CLILocalVersion{}
	}
	cp := make(map[string]CLILocalVersion, len(cur.items)+1)
	for k, v := range cur.items {
		cp[k] = v
	}
	cp[item.Kind] = item
	cur.items = cp
	cur.status = "ok"
	cur.probedAt = now
	cur.expiresAt = now.Add(cliUpdateCacheTTL)
	cur.lastError = ""
	cur.refreshing = false
	m.machines[norm] = cur
	m.mu.Unlock()
}

func (m *cliUpdateManager) resetMachineCacheForReconnect(machineID string) {
	norm := normalizeRoutedMachine(machineID)
	if norm == "" {
		return
	}
	m.mu.Lock()
	if cur, ok := m.machines[norm]; ok {
		if cur.status == "unsupported" || cur.status == "error" || cur.status == "offline" {
			delete(m.machines, norm)
		}
	}
	m.mu.Unlock()
}

func (m *cliUpdateManager) deleteMachineCache(machineID string) {
	norm := normalizeRoutedMachine(machineID)
	if norm == "" {
		return
	}
	m.mu.Lock()
	delete(m.machines, norm)
	m.mu.Unlock()
}

func (m *cliUpdateManager) tryStartUpstreamRefreshLocked(kind string, now time.Time) bool {
	cur := m.upstream[kind]
	if cur.refreshing {
		return false
	}
	if !cur.expiresAt.IsZero() && now.Before(cur.expiresAt) {
		return false
	}
	cur.refreshing = true
	m.upstream[kind] = cur
	return true
}

func (m *cliUpdateManager) tryStartMachineRefreshLocked(machineID string, now time.Time) bool {
	norm := normalizeRoutedMachine(machineID)
	cur := m.machines[norm]
	if cur.refreshing {
		return false
	}
	if !cur.expiresAt.IsZero() && now.Before(cur.expiresAt) {
		return false
	}
	cur.refreshing = true
	m.machines[norm] = cur
	return true
}

func (m *cliUpdateManager) refreshAllSync(ctx context.Context) {
	var wg sync.WaitGroup
	for _, k := range []string{"codex", "claude"} {
		wg.Add(1)
		go func(kind string) {
			defer wg.Done()
			m.refreshUpstreamKind(ctx, kind)
		}(k)
	}
	machines := m.knownFleetMachines()
	for _, fm := range machines {
		if !fm.Local && !fm.Online {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			m.refreshMachine(ctx, id)
		}(fm.ID)
	}
	wg.Wait()
}

func (m *cliUpdateManager) knownFleetMachines() []Machine {
	if m == nil || m.s == nil || m.s.fleet == nil {
		return []Machine{{ID: "", Name: "Hub", Local: true, Online: true}}
	}
	return m.s.fleet.Machines()
}

func (m *cliUpdateManager) warmAsync(machineID string) {
	norm := normalizeRoutedMachine(machineID)
	now := m.now()
	var needUpstream []string
	needMachine := false

	m.mu.Lock()
	for _, k := range []string{"codex", "claude"} {
		if m.tryStartUpstreamRefreshLocked(k, now) {
			needUpstream = append(needUpstream, k)
		}
	}
	if m.tryStartMachineRefreshLocked(norm, now) {
		needMachine = true
	}
	m.mu.Unlock()

	for _, k := range needUpstream {
		go func(kind string) {
			ctx, cancel := context.WithTimeout(context.Background(), cliUpstreamTimeout+time.Second)
			defer cancel()
			m.refreshUpstreamKind(ctx, kind)
		}(k)
	}
	if needMachine {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), cliNodeProbeTimeout+cliLocalProbeTimeout)
			defer cancel()
			m.refreshMachine(ctx, norm)
			if norm != "" && m.isAutoUpgradeEnabled() {
				m.signalWake()
			}
		}()
	}
}

func (s *Server) warmCLIUpdatesAsync(machineID string) {
	if s == nil || s.node {
		return
	}
	u := s.cliUpdateMgr()
	if machineID != "" {
		u.resetMachineCacheForReconnect(machineID)
	}
	u.warmAsync(machineID)
}

func (m *cliUpdateManager) snapshot(triggerAsync bool) CLIUpdatesSnapshot {
	now := m.now()
	fleetMachines := m.knownFleetMachines()

	var startUpstream []string
	var startMachines []string

	m.mu.Lock()
	if triggerAsync {
		for _, k := range []string{"codex", "claude"} {
			if m.tryStartUpstreamRefreshLocked(k, now) {
				startUpstream = append(startUpstream, k)
			}
		}
		for _, fm := range fleetMachines {
			if !fm.Local && !fm.Online {
				continue
			}
			if m.tryStartMachineRefreshLocked(fm.ID, now) {
				startMachines = append(startMachines, fm.ID)
			}
		}
	}

	upCopy := make(map[string]cliUpstreamCacheEntry, len(m.upstream))
	refreshing := false
	var latestChecked time.Time
	for k, v := range m.upstream {
		upCopy[k] = v
		if v.refreshing {
			refreshing = true
		}
		if v.checkedAt.After(latestChecked) {
			latestChecked = v.checkedAt
		}
	}
	machCopy := make(map[string]cliMachineCacheEntry, len(m.machines))
	for k, v := range m.machines {
		cp := v
		if v.items != nil {
			cp.items = make(map[string]CLILocalVersion, len(v.items))
			for ik, iv := range v.items {
				cp.items[ik] = iv
			}
		}
		machCopy[k] = cp
		if v.refreshing {
			refreshing = true
		}
		if v.probedAt.After(latestChecked) {
			latestChecked = v.probedAt
		}
	}
	m.mu.Unlock()

	for _, k := range startUpstream {
		go func(kind string) {
			ctx, cancel := context.WithTimeout(context.Background(), cliUpstreamTimeout+time.Second)
			defer cancel()
			m.refreshUpstreamKind(ctx, kind)
		}(k)
	}
	for _, id := range startMachines {
		go func(mid string) {
			ctx, cancel := context.WithTimeout(context.Background(), cliNodeProbeTimeout+cliLocalProbeTimeout)
			defer cancel()
			m.refreshMachine(ctx, mid)
		}(id)
	}

	// Cross-machine peer maximum (used as primary source for agy, and fallback if npm source unavailable).
	type peerBest struct {
		version string
		machine string
		name    string
	}
	peers := map[string]peerBest{}
	for _, fm := range fleetMachines {
		if !fm.Local && !fm.Online {
			continue
		}
		entry, ok := machCopy[normalizeRoutedMachine(fm.ID)]
		if !ok {
			continue
		}
		for _, k := range cliUpdateKinds {
			item, exists := entry.items[k]
			if !exists || !item.Installed || item.Version == "" {
				continue
			}
			if _, ok := parseCLISemver(item.Version); !ok {
				continue
			}
			cur := peers[k]
			if cur.version == "" {
				peers[k] = peerBest{version: item.Version, machine: fm.ID, name: fm.Name}
			} else if cmp, ok := compareCLISemver(cur.version, item.Version); ok && cmp < 0 {
				peers[k] = peerBest{version: item.Version, machine: fm.ID, name: fm.Name}
			}
		}
	}

	upstream := make(map[string]CLIUpstreamStatus, len(cliUpdateKinds))
	for _, k := range cliUpdateKinds {
		us := CLIUpstreamStatus{Kind: k}
		if k != "agy" {
			ue := upCopy[k]
			us.Error = ue.lastError
			if !ue.checkedAt.IsZero() {
				us.CheckedAt = ue.checkedAt.UnixMilli()
			}
			if ue.latest != "" {
				us.Latest = ue.latest
				us.Source = "npm"
			} else if pb, ok := peers[k]; ok && pb.version != "" {
				us.Latest = pb.version
				us.Source = "peer"
				us.PeerMachine = pb.machine
				us.PeerName = pb.name
			}
		} else if pb, ok := peers[k]; ok && pb.version != "" {
			us.Latest = pb.version
			us.Source = "peer"
			us.PeerMachine = pb.machine
			us.PeerName = pb.name
		}
		upstream[k] = us
	}

	outdated := []CLIOutdatedEntry{}
	machines := make([]CLIMachineStatus, 0, len(fleetMachines))
	for _, fm := range fleetMachines {
		ms := CLIMachineStatus{
			ID:     fm.ID,
			Name:   fm.Name,
			Local:  fm.Local,
			Online: fm.Local || fm.Online,
			OS:     fm.OS,
			Items:  map[string]CLIItemView{},
		}
		if fm.Local && ms.OS == "" {
			ms.OS = m.hostOS() + "/" + m.hostArch()
		}
		if !ms.Online {
			ms.Status = "offline"
			machines = append(machines, ms)
			continue
		}
		entry, hasEntry := machCopy[normalizeRoutedMachine(fm.ID)]
		if !hasEntry || entry.status == "" {
			ms.Status = "pending"
			machines = append(machines, ms)
			continue
		}
		ms.Status = entry.status
		ms.Error = entry.lastError
		if !entry.probedAt.IsZero() {
			ms.ProbedAt = entry.probedAt.UnixMilli()
		}
		for _, k := range cliUpdateKinds {
			lv, exists := entry.items[k]
			if !exists {
				continue
			}
			iv := CLIItemView{CLILocalVersion: lv}
			if m.s != nil && m.s.sup != nil {
				iv.IsRouter = m.s.sup.isActiveRouterEngine(fm.ID, k)
			}
			us := upstream[k]
			if lv.Installed && lv.Version != "" && us.Latest != "" {
				// For peer-sourced latest, only flag machines strictly behind the peer.
				if isCLIVersionOutdated(lv.Version, us.Latest) {
					iv.Latest = us.Latest
					iv.LatestSource = us.Source
					iv.LatestPeer = us.PeerName
					iv.HasUpdate = true
					outdated = append(outdated, CLIOutdatedEntry{
						Machine:     fm.ID,
						MachineName: fm.Name,
						Kind:        k,
						Current:     lv.Version,
						Latest:      us.Latest,
						Source:      us.Source,
						PeerName:    us.PeerName,
					})
				} else if us.Source == "npm" {
					iv.Latest = us.Latest
					iv.LatestSource = us.Source
				}
			}
			ms.Items[k] = iv
		}
		machines = append(machines, ms)
	}

	var checkedMs int64
	if !latestChecked.IsZero() {
		checkedMs = latestChecked.UnixMilli()
	}
	return CLIUpdatesSnapshot{
		OK:            true,
		CheckedAt:     checkedMs,
		TTLSeconds:    int(cliUpdateCacheTTL / time.Second),
		Refreshing:    refreshing,
		AutoUpgrade:   m.isAutoUpgradeEnabled(),
		OutdatedCount: len(outdated),
		Outdated:      outdated,
		Upstream:      upstream,
		Machines:      machines,
	}
}

func (m *cliUpdateManager) tryAcquireApply(machineID, kind string) bool {
	key := normalizeRoutedMachine(machineID) + "\x00" + kind
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applying[key] {
		return false
	}
	m.applying[key] = true
	return true
}

func (m *cliUpdateManager) releaseApply(machineID, kind string) {
	key := normalizeRoutedMachine(machineID) + "\x00" + kind
	m.mu.Lock()
	delete(m.applying, key)
	m.mu.Unlock()
}

func (m *cliUpdateManager) isAutoUpgradeEnabled() bool {
	if m == nil || m.s == nil || m.s.sup == nil {
		return false
	}
	sp := m.s.sup
	sp.mu.Lock()
	enabled := sp.st != nil && sp.st.Settings.CLIAutoUpgrade
	sp.mu.Unlock()
	return enabled
}

func (m *cliUpdateManager) signalWake() {
	if m == nil || m.wakeCh == nil {
		return
	}
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *cliUpdateManager) NotifyAutoUpgradeEnabled() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.forceNextCheck = true
	m.autoFailBackoff = map[string]cliAutoFailState{}
	m.mu.Unlock()
	m.signalWake()
}

func (m *cliUpdateManager) consumeForceNextCheck() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	force := m.forceNextCheck
	m.forceNextCheck = false
	return force
}

func (m *cliUpdateManager) agyAutoInterval() time.Duration {
	if m != nil && m.agyAutoCheckInterval > 0 {
		return m.agyAutoCheckInterval
	}
	return cliAgyAutoCheckInterval
}

func (m *cliUpdateManager) isAgyAutoCheckDue(machineID string, now time.Time) bool {
	norm := normalizeRoutedMachine(machineID)
	interval := m.agyAutoInterval()
	m.mu.Lock()
	last := m.agyLastAutoAt[norm]
	m.mu.Unlock()
	return last.IsZero() || now.Sub(last) >= interval
}

func (m *cliUpdateManager) recordAgyAutoRun(machineID string, now time.Time) {
	norm := normalizeRoutedMachine(machineID)
	m.mu.Lock()
	if m.agyLastAutoAt == nil {
		m.agyLastAutoAt = map[string]time.Time{}
	}
	m.agyLastAutoAt[norm] = now
	m.mu.Unlock()
}

func (m *cliUpdateManager) isAutoBackedOff(machineID, kind string, now time.Time) bool {
	key := normalizeRoutedMachine(machineID) + "\x00" + kind
	m.mu.Lock()
	st, ok := m.autoFailBackoff[key]
	m.mu.Unlock()
	return ok && !st.nextTryAt.IsZero() && now.Before(st.nextTryAt)
}

func (m *cliUpdateManager) recordAutoFailure(machineID, kind, errMsg string, now time.Time) time.Duration {
	key := normalizeRoutedMachine(machineID) + "\x00" + kind
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.autoFailBackoff == nil {
		m.autoFailBackoff = map[string]cliAutoFailState{}
	}
	st := m.autoFailBackoff[key]
	st.failures++
	delay := cliAutoFailBaseBackoff
	for i := 1; i < st.failures && delay < cliAutoFailMaxBackoff; i++ {
		delay *= 2
	}
	if delay > cliAutoFailMaxBackoff {
		delay = cliAutoFailMaxBackoff
	}
	st.nextTryAt = now.Add(delay)
	st.lastErr = truncateCLIOutput(errMsg, 180)
	m.autoFailBackoff[key] = st
	return delay
}

func (m *cliUpdateManager) clearAutoFailure(machineID, kind string) {
	key := normalizeRoutedMachine(machineID) + "\x00" + kind
	m.mu.Lock()
	delete(m.autoFailBackoff, key)
	m.mu.Unlock()
}

func (m *cliUpdateManager) needsAutoRefresh(now time.Time) bool {
	fleetMachines := m.knownFleetMachines()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range []string{"codex", "claude"} {
		ue := m.upstream[k]
		if ue.expiresAt.IsZero() || !now.Before(ue.expiresAt) {
			return true
		}
	}
	for _, fm := range fleetMachines {
		if !fm.Local && !fm.Online {
			continue
		}
		me := m.machines[normalizeRoutedMachine(fm.ID)]
		if me.status == "" || me.expiresAt.IsZero() || !now.Before(me.expiresAt) {
			return true
		}
	}
	return false
}

func (m *cliUpdateManager) runAutoUpgradePass(ctx context.Context, forceRefresh bool) cliAutoUpgradeReport {
	var report cliAutoUpgradeReport
	if m == nil || m.s == nil || !m.isAutoUpgradeEnabled() || ctx.Err() != nil {
		return report
	}
	if !m.autoPassMu.TryLock() {
		report.SkippedReentrant = true
		return report
	}
	defer m.autoPassMu.Unlock()

	if forceRefresh || m.needsAutoRefresh(m.now()) {
		m.refreshAllSync(ctx)
		if !m.isAutoUpgradeEnabled() || ctx.Err() != nil {
			return report
		}
	}

	snap := m.snapshot(false)
	now := m.now()
	type autoCandidate struct {
		machine     string
		machineName string
		kind        string
		from        string
		isRouter    bool
		periodicAgy bool
	}
	var cands []autoCandidate
	for _, ms := range snap.Machines {
		if !ms.Online || ms.Status != "ok" {
			continue
		}
		mid := normalizeRoutedMachine(ms.ID)
		for _, k := range cliUpdateKinds {
			iv, ok := ms.Items[k]
			if !ok || !iv.Installed || !iv.CanAutoUpgrade {
				continue
			}
			periodicAgy := false
			if !iv.HasUpdate {
				if k != "agy" || !m.isAgyAutoCheckDue(mid, now) {
					continue
				}
				periodicAgy = true
			}
			if m.isAutoBackedOff(mid, k, now) {
				report.SkippedBackoff++
				continue
			}
			isRouter := iv.IsRouter || (m.s.sup != nil && m.s.sup.isActiveRouterEngine(mid, k))
			cands = append(cands, autoCandidate{
				machine:     mid,
				machineName: ms.Name,
				kind:        k,
				from:        iv.Version,
				isRouter:    isRouter,
				periodicAgy: periodicAgy,
			})
		}
	}

	runOne := func(c autoCandidate) {
		item := CLIApplyAllItemResult{
			Machine:     c.machine,
			MachineName: c.machineName,
			Kind:        c.kind,
			From:        c.from,
			IsRouter:    c.isRouter,
		}
		if c.machine != "" {
			if m.s.fleet == nil {
				item.Status = "failed"
				item.Error = "节点列表不可用"
				m.recordAutoFailure(c.machine, c.kind, item.Error, m.now())
				report.Failed = append(report.Failed, item)
				return
			}
			if _, err := m.s.fleet.machine(c.machine); err != nil {
				item.Status = "skipped_busy"
				item.Reason = "节点离线（" + c.machine + "）"
				report.SkippedBusy = append(report.SkippedBusy, item)
				return
			}
		}
		if m.s.sup != nil {
			if idle, reason := m.s.sup.isMachineEngineIdleForCLIUpgrade(c.machine, c.kind); !idle {
				item.Status = "skipped_busy"
				item.Reason = reason
				report.SkippedBusy = append(report.SkippedBusy, item)
				return
			}
		} else if c.machine == "" && m.s.engines != nil && m.s.engines.ActiveWorkCountForKind(c.kind) > 0 {
			item.Status = "skipped_busy"
			item.Reason = fmt.Sprintf("本机存在活跃的 %s 引擎会话", firstNonEmpty(agentNames[c.kind], c.kind))
			report.SkippedBusy = append(report.SkippedBusy, item)
			return
		}
		if !m.tryAcquireApply(c.machine, c.kind) {
			item.Status = "skipped_busy"
			item.Reason = "该引擎升级已在进行中"
			report.SkippedBusy = append(report.SkippedBusy, item)
			return
		}
		defer m.releaseApply(c.machine, c.kind)

		var (
			code int
			res  cliLocalUpgradeResult
		)
		if c.machine == "" {
			code, res = m.s.executeLocalCLIUpgrade(ctx, c.kind)
		} else {
			code, res = m.s.forwardNodeCLIUpgrade(ctx, c.machine, c.kind)
		}
		if res.From != "" {
			item.From = res.From
		}
		if res.Busy || code == http.StatusConflict {
			item.Status = "skipped_busy"
			item.Reason = firstNonEmpty(res.Error, "当前存在活跃任务，已跳过")
			report.SkippedBusy = append(report.SkippedBusy, item)
			return
		}
		if res.ManualOnly {
			if res.Item.Kind != "" {
				m.updateCachedMachineItem(c.machine, res.Item)
			}
			item.Status = "skipped_manual"
			item.Reason = firstNonEmpty(res.Error, "当前安装方式需手动升级")
			item.RecommendedCmd = res.RecommendedCmd
			report.SkippedManual = append(report.SkippedManual, item)
			return
		}
		if code != http.StatusOK || !res.OK {
			item.Status = "failed"
			item.Error = firstNonEmpty(res.Error, "CLI 自动升级失败")
			delay := m.recordAutoFailure(c.machine, c.kind, item.Error, m.now())
			log.Printf("cli auto-upgrade: failed %s/%s (%s), backoff %s", firstNonEmpty(c.machineName, firstNonEmpty(c.machine, "hub")), c.kind, truncateCLIOutput(item.Error, 160), delay)
			report.Failed = append(report.Failed, item)
			return
		}
		m.clearAutoFailure(c.machine, c.kind)
		if c.kind == "agy" {
			m.recordAgyAutoRun(c.machine, m.now())
		}
		if res.Item.Kind != "" {
			m.updateCachedMachineItem(c.machine, res.Item)
		} else {
			m.refreshMachine(ctx, c.machine)
		}
		item.To = res.To
		item.Changed = res.Changed
		if res.Changed {
			m.s.invalidateMachineModels(c.machine, c.kind)
			item.Status = "upgraded"
			report.Upgraded = append(report.Upgraded, item)
		} else {
			item.Status = "checked"
			report.Checked = append(report.Checked, item)
		}
	}

	for _, c := range cands {
		if !m.isAutoUpgradeEnabled() || ctx.Err() != nil {
			break
		}
		runOne(c)
	}

	if len(report.Upgraded) > 0 || len(report.Checked) > 0 || len(report.SkippedBusy) > 0 || len(report.SkippedManual) > 0 || len(report.Failed) > 0 || report.SkippedBackoff > 0 {
		log.Printf("cli auto-upgrade: upgraded=%d checked=%d skipped_busy=%d skipped_manual=%d skipped_backoff=%d failed=%d",
			len(report.Upgraded), len(report.Checked), len(report.SkippedBusy), len(report.SkippedManual), report.SkippedBackoff, len(report.Failed))
	}
	return report
}

func (s *Server) runCLIUpdateLoop(ctx context.Context) {
	if s == nil || s.node {
		return
	}
	m := s.cliUpdateMgr()
	initDelay := m.autoInitDelay
	if initDelay <= 0 {
		initDelay = cliAutoInitDelay
	}
	checkInterval := m.autoCheckInterval
	if checkInterval <= 0 {
		checkInterval = cliUpdateCacheTTL
	}
	retryInterval := m.autoIdleRetryInterval
	if retryInterval <= 0 {
		retryInterval = cliAutoIdleRetryInterval
	}
	initTimer := time.NewTimer(initDelay)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-m.wakeCh:
		initTimer.Stop()
	case <-initTimer.C:
	}
	var lastFullCheck time.Time
	for ctx.Err() == nil {
		force := m.consumeForceNextCheck()
		if !force && (lastFullCheck.IsZero() || m.now().Sub(lastFullCheck) >= checkInterval) {
			force = true
		}
		wait := checkInterval
		if m.isAutoUpgradeEnabled() {
			rep := m.runAutoUpgradePass(ctx, force)
			if force {
				lastFullCheck = m.now()
			}
			if len(rep.SkippedBusy) > 0 {
				wait = retryInterval
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-m.wakeCh:
			t.Stop()
		case <-t.C:
		}
	}
}

// ---------------------------------------------------------------- HTTP handlers

func (s *Server) handleNodeCLILocalVersions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cliUpdateMgr().probeLocalCLIVersions(r.Context(), s.home))
}

func (s *Server) handleNodeCLIUpgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的升级请求"})
				return
			}
		}
	}
	code, res := s.executeLocalCLIUpgrade(r.Context(), strings.ToLower(strings.TrimSpace(req.Kind)))
	writeJSON(w, code, res)
}

func (s *Server) handleCLIUpdates(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cliUpdateMgr().snapshot(true))
}

func (s *Server) handleCLIUpdatesCheck(w http.ResponseWriter, r *http.Request) {
	u := s.cliUpdateMgr()
	u.refreshAllSync(r.Context())
	if u.isAutoUpgradeEnabled() {
		u.signalWake()
	}
	writeJSON(w, http.StatusOK, u.snapshot(false))
}

func (s *Server) handleCLIUpdateApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Machine       string `json:"machine"`
		Kind          string `json:"kind"`
		ConfirmRouter bool   `json:"confirm_router"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的 CLI 升级请求"})
				return
			}
		}
	}
	machine := normalizeRoutedMachine(req.Machine)
	canon := kinds[strings.ToLower(strings.TrimSpace(req.Kind))]
	if canon == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不支持的智能体类型"})
		return
	}

	if machine != "" {
		if s.fleet == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "节点列表不可用"})
			return
		}
		if _, err := s.fleet.machine(machine); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "这台电脑现在不在线（" + machine + "）"})
			return
		}
	}

	// Idle gate runs before router confirmation or any upgrade attempt.
	if s.sup != nil {
		if idle, reason := s.sup.isMachineEngineIdleForCLIUpgrade(machine, canon); !idle {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":  "当前存在活跃任务，已拒绝升级：" + reason,
				"busy":   true,
				"reason": reason,
			})
			return
		}
	} else if machine == "" && s.engines != nil && s.engines.ActiveWorkCountForKind(canon) > 0 {
		reason := fmt.Sprintf("本机存在活跃的 %s 引擎会话", firstNonEmpty(agentNames[canon], canon))
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "当前存在活跃任务，已拒绝升级：" + reason,
			"busy":   true,
			"reason": reason,
		})
		return
	}

	// Router engine protection requires explicit confirm_router=true.
	if s.sup != nil && s.sup.isActiveRouterEngine(machine, canon) && !req.ConfirmRouter {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":                "该引擎正承载当前 Collie 主脑，升级可能会短暂中断主脑会话，请二次确认后再继续",
			"needs_confirm_router": true,
			"machine":              machine,
			"kind":                 canon,
		})
		return
	}

	u := s.cliUpdateMgr()
	if !u.tryAcquireApply(machine, canon) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "该引擎升级已在进行中，请稍候",
			"busy":  true,
		})
		return
	}
	defer u.releaseApply(machine, canon)

	var (
		code int
		res  cliLocalUpgradeResult
	)
	if machine == "" {
		code, res = s.executeLocalCLIUpgrade(r.Context(), canon)
	} else {
		code, res = s.forwardNodeCLIUpgrade(r.Context(), machine, canon)
	}

	if code != http.StatusOK || !res.OK {
		resp := map[string]any{
			"error": firstNonEmpty(res.Error, "CLI 升级失败"),
		}
		if res.Busy {
			resp["busy"] = true
		}
		if res.ManualOnly {
			resp["manual_only"] = true
		}
		if res.RecommendedCmd != "" {
			resp["recommended_cmd"] = res.RecommendedCmd
		}
		if code == http.StatusNotImplemented {
			resp["unsupported"] = true
		}
		writeJSON(w, code, resp)
		return
	}

	if res.Item.Kind != "" {
		u.updateCachedMachineItem(machine, res.Item)
	} else {
		u.refreshMachine(r.Context(), machine)
	}
	s.invalidateMachineModels(machine, canon)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"machine": machine,
		"kind":    canon,
		"from":    res.From,
		"to":      res.To,
		"changed": res.Changed,
		"output":  res.Output,
		"status":  u.snapshot(false),
	})
}

type cliApplyAllCandidate struct {
	Machine     string `json:"machine"`
	MachineName string `json:"machine_name"`
	Kind        string `json:"kind"`
	From        string `json:"from,omitempty"`
	Latest      string `json:"latest,omitempty"`
	IsRouter    bool   `json:"is_router,omitempty"`
}

type CLIApplyAllItemResult struct {
	Machine        string `json:"machine"`
	MachineName    string `json:"machine_name"`
	Kind           string `json:"kind"`
	Status         string `json:"status"` // upgraded | skipped_busy | skipped_manual | failed
	From           string `json:"from,omitempty"`
	To             string `json:"to,omitempty"`
	Changed        bool   `json:"changed,omitempty"`
	IsRouter       bool   `json:"is_router,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Error          string `json:"error,omitempty"`
	RecommendedCmd string `json:"recommended_cmd,omitempty"`
}

func (s *Server) handleCLIUpdateApplyAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Machine       *string `json:"machine"`
		ConfirmRouter bool    `json:"confirm_router"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的批量升级请求"})
				return
			}
		}
	}

	hasFilter := false
	filterMachine := ""
	if req.Machine != nil {
		rawMachine := strings.TrimSpace(*req.Machine)
		if rawMachine != "" && !strings.EqualFold(rawMachine, "all") {
			hasFilter = true
			filterMachine = normalizeRoutedMachine(rawMachine)
			if filterMachine != "" {
				if s.fleet == nil {
					writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "节点列表不可用"})
					return
				}
				if _, err := s.fleet.machine(filterMachine); err != nil {
					writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "这台电脑现在不在线（" + filterMachine + "）"})
					return
				}
			}
		}
	}

	u := s.cliUpdateMgr()
	snap := u.snapshot(false)
	if snap.CheckedAt == 0 {
		u.refreshAllSync(r.Context())
		snap = u.snapshot(false)
	}

	candidates := []cliApplyAllCandidate{}
	routerItems := []cliApplyAllCandidate{}
	for _, m := range snap.Machines {
		if !m.Online || m.Status != "ok" {
			continue
		}
		mid := normalizeRoutedMachine(m.ID)
		if hasFilter && mid != filterMachine {
			continue
		}
		for _, k := range cliUpdateKinds {
			iv, ok := m.Items[k]
			if !ok || !iv.Installed || !iv.HasUpdate || !iv.CanAutoUpgrade {
				continue
			}
			isRouter := iv.IsRouter || (s.sup != nil && s.sup.isActiveRouterEngine(mid, k))
			cand := cliApplyAllCandidate{
				Machine:     mid,
				MachineName: m.Name,
				Kind:        k,
				From:        iv.Version,
				Latest:      iv.Latest,
				IsRouter:    isRouter,
			}
			candidates = append(candidates, cand)
			if isRouter {
				routerItems = append(routerItems, cand)
			}
		}
	}

	upgraded := []CLIApplyAllItemResult{}
	skipped := []CLIApplyAllItemResult{}
	failed := []CLIApplyAllItemResult{}
	results := []CLIApplyAllItemResult{}

	if len(candidates) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"total":    0,
			"upgraded": upgraded,
			"skipped":  skipped,
			"failed":   failed,
			"results":  results,
			"counts":   map[string]int{"upgraded": 0, "skipped": 0, "failed": 0},
			"status":   snap,
		})
		return
	}

	if len(routerItems) > 0 && !req.ConfirmRouter {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":                "待升级项包含当前 Collie 主脑引擎，升级可能会短暂中断主脑会话，请二次确认后再继续",
			"needs_confirm_router": true,
			"router_items":         routerItems,
			"candidates":           candidates,
		})
		return
	}

	runOne := func(c cliApplyAllCandidate) CLIApplyAllItemResult {
		item := CLIApplyAllItemResult{
			Machine:     c.Machine,
			MachineName: c.MachineName,
			Kind:        c.Kind,
			From:        c.From,
			IsRouter:    c.IsRouter,
		}
		if c.Machine != "" {
			if s.fleet == nil {
				item.Status = "failed"
				item.Error = "节点列表不可用"
				return item
			}
			if _, err := s.fleet.machine(c.Machine); err != nil {
				item.Status = "failed"
				item.Error = "这台电脑现在不在线（" + c.Machine + "）"
				return item
			}
		}
		if s.sup != nil {
			if idle, reason := s.sup.isMachineEngineIdleForCLIUpgrade(c.Machine, c.Kind); !idle {
				item.Status = "skipped_busy"
				item.Reason = reason
				return item
			}
		} else if c.Machine == "" && s.engines != nil && s.engines.ActiveWorkCountForKind(c.Kind) > 0 {
			item.Status = "skipped_busy"
			item.Reason = fmt.Sprintf("本机存在活跃的 %s 引擎会话", firstNonEmpty(agentNames[c.Kind], c.Kind))
			return item
		}
		if !u.tryAcquireApply(c.Machine, c.Kind) {
			item.Status = "skipped_busy"
			item.Reason = "该引擎升级已在进行中"
			return item
		}
		defer u.releaseApply(c.Machine, c.Kind)

		var (
			code int
			res  cliLocalUpgradeResult
		)
		if c.Machine == "" {
			code, res = s.executeLocalCLIUpgrade(r.Context(), c.Kind)
		} else {
			code, res = s.forwardNodeCLIUpgrade(r.Context(), c.Machine, c.Kind)
		}
		if res.From != "" {
			item.From = res.From
		}
		if res.Busy || code == http.StatusConflict {
			item.Status = "skipped_busy"
			item.Reason = firstNonEmpty(res.Error, "当前存在活跃任务，已跳过")
			return item
		}
		if res.ManualOnly {
			item.Status = "skipped_manual"
			item.Reason = firstNonEmpty(res.Error, "当前安装方式需手动升级")
			item.RecommendedCmd = res.RecommendedCmd
			return item
		}
		if code != http.StatusOK || !res.OK {
			item.Status = "failed"
			item.Error = firstNonEmpty(res.Error, "CLI 升级失败")
			return item
		}
		if res.Item.Kind != "" {
			u.updateCachedMachineItem(c.Machine, res.Item)
		} else {
			u.refreshMachine(r.Context(), c.Machine)
		}
		s.invalidateMachineModels(c.Machine, c.Kind)
		item.Status = "upgraded"
		item.To = res.To
		item.Changed = res.Changed
		return item
	}

	for _, c := range candidates {
		item := runOne(c)
		results = append(results, item)
		switch item.Status {
		case "upgraded":
			upgraded = append(upgraded, item)
		case "skipped_busy", "skipped_manual":
			skipped = append(skipped, item)
		default:
			failed = append(failed, item)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"total":    len(results),
		"upgraded": upgraded,
		"skipped":  skipped,
		"failed":   failed,
		"results":  results,
		"counts": map[string]int{
			"upgraded": len(upgraded),
			"skipped":  len(skipped),
			"failed":   len(failed),
		},
		"status": u.snapshot(false),
	})
}

func (s *Server) forwardNodeCLIUpgrade(ctx context.Context, machine, kind string) (int, cliLocalUpgradeResult) {
	client, err := s.fleet.Client(machine)
	if err != nil {
		return http.StatusServiceUnavailable, cliLocalUpgradeResult{
			Kind:  kind,
			Error: "这台电脑现在不在线（" + machine + "）",
		}
	}
	uctx, cancel := context.WithTimeout(ctx, cliUpgradeTimeout+15*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]string{"kind": kind})
	req, err := http.NewRequestWithContext(uctx, http.MethodPost, "http://node/api/cli/upgrade", bytes.NewReader(payload))
	if err != nil {
		return http.StatusBadGateway, cliLocalUpgradeResult{Kind: kind, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return http.StatusBadGateway, cliLocalUpgradeResult{Kind: kind, Error: "转发到节点失败：" + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		return http.StatusNotImplemented, cliLocalUpgradeResult{
			Kind:  kind,
			Error: "该节点 Collie 版本较旧，暂不支持远程升级 CLI，请先升级节点 Collie",
		}
	}
	var out cliLocalUpgradeResult
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err := json.Unmarshal(body, &out); err != nil {
		return http.StatusBadGateway, cliLocalUpgradeResult{
			Kind:  kind,
			Error: fmt.Sprintf("节点返回异常（HTTP %d）", resp.StatusCode),
		}
	}
	if out.Kind == "" {
		out.Kind = kind
	}
	return resp.StatusCode, out
}
