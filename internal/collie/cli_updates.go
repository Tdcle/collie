package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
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

const (
	defaultCodexRegistryURL  = "https://registry.npmjs.org/@openai/codex/latest"
	defaultClaudeRegistryURL = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"

	cliUpdateCacheTTL      = 6 * time.Hour
	cliUpdateRetryCooldown = 60 * time.Second
	cliLocalProbeTimeout   = 4 * time.Second
	cliNodeProbeTimeout    = 6 * time.Second
	cliUpstreamTimeout     = 8 * time.Second
	cliUpgradeTimeout      = 3 * time.Minute
	cliNpmPrefixCacheTTL   = 5 * time.Minute
	cliMaxRegistryBytes    = 2 << 20
	cliMaxUpgradeOutput    = 4096
)

type CLILocalVersion struct {
	Kind           string `json:"kind"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	RawVersion     string `json:"raw_version,omitempty"`
	BinPath        string `json:"bin_path,omitempty"`
	TargetPath     string `json:"target_path,omitempty"`
	InstallType    string `json:"install_type,omitempty"` // npm_global | agy_self | launcher_wrapper | homebrew | standalone | missing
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

type cliUpdateManager struct {
	s  *Server
	mu sync.Mutex

	upstream map[string]cliUpstreamCacheEntry
	machines map[string]cliMachineCacheEntry
	applying map[string]bool

	npmPrefixAt    time.Time
	npmPrefixVal   string
	npmPrefixFound bool

	// Deterministic seams for tests.
	httpClient    *http.Client
	registryURLs  map[string]string
	nowFn         func() time.Time
	goos          string
	lookupBinFn   func(name, home string) string
	probeCmdFn    func(ctx context.Context, kind, binPath string) (string, error)
	npmPrefixFn   func(ctx context.Context) (string, bool)
	writableDirFn func(dir string) bool
	runUpgradeFn  func(ctx context.Context, kind string, info CLILocalVersion) (string, error)
}

func (s *Server) cliUpdateMgr() *cliUpdateManager {
	s.cliUpdOnce.Do(func() {
		s.cliUpdater = newCLIUpdateManager(s)
	})
	return s.cliUpdater
}

func newCLIUpdateManager(s *Server) *cliUpdateManager {
	return &cliUpdateManager{
		s:        s,
		upstream: map[string]cliUpstreamCacheEntry{},
		machines: map[string]cliMachineCacheEntry{},
		applying: map[string]bool{},
		registryURLs: map[string]string{
			"codex":  defaultCodexRegistryURL,
			"claude": defaultClaudeRegistryURL,
		},
		nowFn: time.Now,
		goos:  runtime.GOOS,
	}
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
	if shellWrap {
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
		OS:       m.hostOS() + "/" + runtime.GOARCH,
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

func (m *cliUpdateManager) runLocalUpgradeCmd(ctx context.Context, kind string, info CLILocalVersion, home string) (string, error) {
	if m != nil && m.runUpgradeFn != nil {
		return m.runUpgradeFn(ctx, kind, info)
	}
	uctx, cancel := context.WithTimeout(ctx, cliUpgradeTimeout)
	defer cancel()
	var cmd *exec.Cmd
	switch kind {
	case "agy":
		if info.BinPath == "" {
			return "", errors.New("未找到 agy 可执行文件")
		}
		cmd = exec.CommandContext(uctx, info.BinPath, "update")
		cmd.Env = agyUpgradeEnv()
	case "codex", "claude":
		pkg := cliNpmPackages[kind]
		npmBin, err := exec.LookPath("npm")
		if err != nil {
			return "", errors.New("未找到 npm 命令")
		}
		cmd = exec.CommandContext(uctx, npmBin, "install", "-g", pkg+"@latest")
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
			ms.OS = m.hostOS() + "/" + runtime.GOARCH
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
