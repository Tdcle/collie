package collie

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultReleaseRepo   = "Tdcle/collie"
	defaultGitHubAPIBase = "https://api.github.com"
	defaultGitHubDLBase  = "https://github.com"
	defaultCheckInterval = time.Hour
	autoIdlePollInterval = time.Minute
	maxReleaseMetaBytes  = 2 << 20
	maxChecksumBytes     = 256 << 10
	maxBinaryBytes       = 256 << 20
	defaultRestartDelay  = 800 * time.Millisecond
)

var (
	repo                  = defaultReleaseRepo
	errWebReleaseNotFound = errors.New("no published releases on web endpoint")
)

func releaseRepo() string { return envOr("COLLIE_REPO", repo) }

type releaseAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
}

type releaseMetadata struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt time.Time      `json:"published_at"`
	Assets      []releaseAsset `json:"assets"`
}

func (r *releaseMetadata) findAsset(name string) (releaseAsset, bool) {
	if r == nil {
		return releaseAsset{}, false
	}
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return releaseAsset{}, false
}

type nodeSyncState struct {
	MachineID string    `json:"machine_id"`
	Name      string    `json:"name"`
	Version   string    `json:"version,omitempty"`
	Target    string    `json:"target,omitempty"`
	Status    string    `json:"status"` // updated | up_to_date | deferred_busy | skipped_private | error
	Detail    string    `json:"detail,omitempty"`
	At        time.Time `json:"at"`
}

type androidSyncResult struct {
	Synced  bool   `json:"synced"`
	Changed bool   `json:"changed"`
	Tag     string `json:"tag,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Error   string `json:"error,omitempty"`
}

type updateStatus struct {
	Version            string                   `json:"version"`
	Latest             string                   `json:"latest"`
	Outdated           []string                 `json:"outdated"`
	Policy             string                   `json:"policy"`
	Repo               string                   `json:"repo"`
	CustomRepo         string                   `json:"custom_repo"`
	HasUpdate          bool                     `json:"has_update"`
	IsPrivate          bool                     `json:"is_private"`
	NotFound           bool                     `json:"not_found,omitempty"`
	ReleaseURL         string                   `json:"release_url,omitempty"`
	ReleaseName        string                   `json:"release_name,omitempty"`
	CheckedAt          time.Time                `json:"checked_at,omitempty"`
	LastError          string                   `json:"last_error,omitempty"`
	BackoffUntil       time.Time                `json:"backoff_until,omitempty"`
	StagedTag          string                   `json:"staged_tag,omitempty"`
	PendingIdleRestart bool                     `json:"pending_idle_restart"`
	IdleBlockReason    string                   `json:"idle_block_reason,omitempty"`
	AndroidSyncedTag   string                   `json:"android_synced_tag,omitempty"`
	AndroidError       string                   `json:"android_error,omitempty"`
	Nodes              map[string]nodeSyncState `json:"nodes,omitempty"`
}

type updateRequest struct {
	Version        string `json:"version,omitempty"`
	DownloadURL    string `json:"download_url,omitempty"`
	FallbackURL    string `json:"fallback_url,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	Repo           string `json:"repo,omitempty"`
	RequireIdle    bool   `json:"require_idle,omitempty"`
	AllowPrivate   bool   `json:"allow_private,omitempty"`
	SyncNodes      *bool  `json:"sync_nodes,omitempty"`
}

type updateManager struct {
	s       *Server
	mu      sync.Mutex
	applyMu sync.Mutex
	wakeCh  chan struct{}

	repo         string
	etag         string
	release      *releaseMetadata
	sums         map[string]string
	sumsTag      string
	checkedAt    time.Time
	lastError    string
	failures     int
	backoffUntil time.Time
	notFound     bool

	stagedTag          string
	stagedPath         string
	stagedSHA          string
	pendingIdleRestart bool
	idleBlockReason    string

	androidSyncedTag string
	androidSyncedSHA string
	androidError     string

	nodeSync map[string]nodeSyncState

	// Overridable seams for deterministic unit testing.
	httpClient       *http.Client
	apiBase          string
	downloadBase     string
	allowInsecureURL bool
	nowFn            func() time.Time
	versionFn        func() string
	exePathFn        func() (string, error)
	verifyBinFn      func(ctx context.Context, path, tag string) error
	replaceBinFn     func(tmp, exe string) error
	restartFn        func(exe string)
	checkInterval    time.Duration
	restartDelay     time.Duration
}

func (s *Server) updateMgr() *updateManager {
	s.updateMgrOnce.Do(func() {
		s.updater = newUpdateManager(s)
	})
	return s.updater
}

func newUpdateManager(s *Server) *updateManager {
	return &updateManager{
		s:             s,
		wakeCh:        make(chan struct{}, 1),
		nodeSync:      map[string]nodeSyncState{},
		apiBase:       defaultGitHubAPIBase,
		downloadBase:  defaultGitHubDLBase,
		nowFn:         time.Now,
		versionFn:     func() string { return version },
		exePathFn:     defaultExecutablePath,
		verifyBinFn:   defaultVerifyBinary,
		replaceBinFn:  replaceBinary,
		restartFn:     restartSelf,
		checkInterval: defaultCheckInterval,
		restartDelay:  defaultRestartDelay,
	}
}

func defaultExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func defaultVerifyBinary(ctx context.Context, path, tag string) error {
	cmd := exec.CommandContext(ctx, path, "version")
	hideCmd(cmd)
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), tag) {
		return fmt.Errorf("新版本在这台电脑上跑不起来：%v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (u *updateManager) now() time.Time {
	if u.nowFn != nil {
		return u.nowFn()
	}
	return time.Now()
}

func (u *updateManager) currentVersion() string {
	if u.versionFn != nil {
		return u.versionFn()
	}
	return version
}

func (u *updateManager) policyAndCustomRepo() (string, string) {
	if u.s == nil || u.s.sup == nil {
		return UpdatePolicyNotify, ""
	}
	sp := u.s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return UpdatePolicyNotify, ""
	}
	return normalizeUpdatePolicy(sp.st.Settings.UpdatePolicy), sp.st.Settings.UpdateRepo
}

func (u *updateManager) effectiveRepo() string {
	_, custom := u.policyAndCustomRepo()
	if custom != "" {
		if norm, err := normalizeUpdateRepo(custom); err == nil && norm != "" {
			return norm
		}
	}
	if envRepo := strings.TrimSpace(os.Getenv("COLLIE_REPO")); envRepo != "" {
		if norm, err := normalizeUpdateRepo(envRepo); err == nil && norm != "" {
			return norm
		}
	}
	return defaultReleaseRepo
}

func (u *updateManager) NotifyConfigChanged() {
	repo := u.effectiveRepo()
	u.mu.Lock()
	if u.repo != "" && u.repo != repo {
		u.repo = repo
		u.etag = ""
		u.release = nil
		u.sums = nil
		u.sumsTag = ""
		u.lastError = ""
		u.failures = 0
		u.backoffUntil = time.Time{}
		u.notFound = false
		u.stagedTag = ""
		u.stagedPath = ""
		u.stagedSHA = ""
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
	}
	u.mu.Unlock()
	select {
	case u.wakeCh <- struct{}{}:
	default:
	}
}

func (u *updateManager) CachedLatestTag() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.release != nil && parseVersion(u.release.TagName) != nil {
		return u.release.TagName
	}
	return ""
}

func (u *updateManager) client(timeout time.Duration) *http.Client {
	if u.httpClient != nil {
		return u.httpClient
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                  updateProxyFunc,
			ForceAttemptHTTP2:      true,
			MaxResponseHeaderBytes: 64 << 10,
			IdleConnTimeout:        60 * time.Second,
			TLSHandshakeTimeout:    10 * time.Second,
		},
	}
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func updateProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil || isLoopbackHost(req.URL.Host) {
		return nil, nil
	}
	if p, err := http.ProxyFromEnvironment(req); p != nil || err != nil {
		return p, err
	}
	if raw := systemProxyURL(); raw != "" {
		return url.Parse(raw)
	}
	if runtime.GOOS != "windows" {
		const addr = "127.0.0.1:18793"
		c, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return &url.URL{Scheme: "http", Host: addr}, nil
		}
	}
	return nil, nil
}

func validateDownloadURL(raw string, allowInsecure bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid download URL %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecure || isLoopbackHost(u.Host) {
			return nil
		}
		return fmt.Errorf("refusing insecure HTTP download URL %q", raw)
	default:
		return fmt.Errorf("unsupported download URL scheme %q", u.Scheme)
	}
}

func isValidSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// parseVersion reads "v1.2.3" (nil for "dev", "private-*", negative values, and anything else).
func parseVersion(v string) []int {
	v, ok := strings.CutPrefix(strings.TrimSpace(v), "v")
	if !ok {
		return nil
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil
	}
	out := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return nil
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return nil
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		out[i] = n
	}
	return out
}

func isDevOrPrivateVersion(v string) bool {
	return parseVersion(v) == nil
}

func compareVersions(a, b string) (int, bool) {
	pa, pb := parseVersion(a), parseVersion(b)
	if pa == nil || pb == nil {
		return 0, false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// outdated: have is a release older than latest. Builds from source ("dev",
// "private-*") and unknown versions (nodes from before v0.2.5) aren't judged.
func outdated(have, latest string) bool {
	cmp, ok := compareVersions(have, latest)
	return ok && cmp < 0
}

func canUpgrade(have, target string, manual, allowPrivate bool) (bool, string) {
	if parseVersion(target) == nil {
		return false, fmt.Sprintf("目标版本 %q 不是有效的 Release 版本号", target)
	}
	if isDevOrPrivateVersion(have) {
		if allowPrivate {
			return true, ""
		}
		label := strings.TrimSpace(have)
		if label == "" {
			label = "未知版本"
		}
		if !manual {
			return false, fmt.Sprintf("私有开发版（%s）在自动模式下受保护，不覆盖", label)
		}
		return false, fmt.Sprintf("当前为开发版（%s），需显式确认后才可切换到正式 Release %s", label, target)
	}
	cmp, _ := compareVersions(have, target)
	if cmp == 0 {
		return false, "已是最新版本"
	}
	if cmp > 0 {
		return false, fmt.Sprintf("当前版本（%s）高于目标 Release（%s），禁止降级", have, target)
	}
	return true, ""
}

func parseOSArch(osStr string) (goos, goarch string, err error) {
	parts := strings.Split(strings.TrimSpace(osStr), "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", fmt.Errorf("无法识别节点系统架构 %q", osStr)
	}
	return strings.ToLower(strings.TrimSpace(parts[0])), strings.ToLower(strings.TrimSpace(parts[1])), nil
}

// parseSHA256Sums parses standard sha256sum / shasum output lines:
// "<64-hex>  [*|./]<filename>". Rejects malformed or conflicting duplicate lines.
func parseSHA256Sums(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(r, maxChecksumBytes))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if !isValidSHA256Hex(sum) {
			return nil, fmt.Errorf("invalid SHA-256 digest in checksum file: %q", fields[0])
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		name = filepath.Base(name)
		if name == "" || name == "." || name == ".." {
			continue
		}
		if prev, exists := out[name]; exists && prev != sum {
			return nil, fmt.Errorf("conflicting SHA-256 digests for %s", name)
		}
		out[name] = sum
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("checksum file contains no valid entries")
	}
	return out, nil
}

func (u *updateManager) apiEndpoint(path string) string {
	base := strings.TrimRight(u.apiBase, "/")
	if base == "" {
		base = defaultGitHubAPIBase
	}
	return base + path
}

func (u *updateManager) downloadEndpoint(repoSlug, tag, asset string) string {
	base := strings.TrimRight(u.downloadBase, "/")
	if base == "" {
		base = defaultGitHubDLBase
	}
	return base + "/" + repoSlug + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(asset)
}

func (u *updateManager) webLatestReleaseEndpoint(repoSlug string) string {
	base := strings.TrimRight(u.downloadBase, "/")
	if base == "" {
		base = defaultGitHubDLBase
	}
	return base + "/" + repoSlug + "/releases/latest"
}

func isGitHubAPIURL(raw *url.URL) bool {
	if raw == nil || raw.User != nil {
		return false
	}
	return strings.EqualFold(raw.Scheme, "https") && strings.EqualFold(raw.Host, "api.github.com")
}

func (u *updateManager) githubPAT() string {
	if u == nil || u.s == nil {
		return ""
	}
	if strings.TrimSpace(u.s.home) == "" && strings.TrimSpace(os.Getenv("COLLIE_HOME")) == "" {
		return ""
	}
	token, err := readPAT(secretsDir(u.s.home))
	if err != nil {
		return ""
	}
	return token
}

// applyGitHubAPIAuth attaches Hub's GitHub PAT strictly to https://api.github.com
// requests and never to non-GitHub or insecure endpoints.
func (u *updateManager) applyGitHubAPIAuth(req *http.Request) bool {
	if req == nil || !isGitHubAPIURL(req.URL) {
		return false
	}
	token := u.githubPAT()
	if token == "" {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return true
}

func (u *updateManager) apiClient(timeout time.Duration) *http.Client {
	c := *u.client(timeout)
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return http.ErrUseLastResponse
		}
		if r.Header.Get("Authorization") != "" && !isGitHubAPIURL(r.URL) {
			r.Header.Del("Authorization")
			return http.ErrUseLastResponse
		}
		if len(via) > 0 && isGitHubAPIURL(via[0].URL) && !isGitHubAPIURL(r.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &c
}

func (u *updateManager) noRedirectClient(timeout time.Duration) *http.Client {
	c := *u.client(timeout)
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &c
}

func parseLatestReleaseRedirect(reqURL *url.URL, statusCode int, location, repoSlug string) (tag, htmlURL string, err error) {
	switch statusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", "", fmt.Errorf("unexpected status HTTP %d from web releases endpoint", statusCode)
	}
	location = strings.TrimSpace(location)
	if location == "" {
		return "", "", errors.New("empty Location header from web releases endpoint")
	}
	if strings.ContainsAny(location, "\r\n\\") {
		return "", "", fmt.Errorf("invalid release redirect location %q", location)
	}
	locURL, perr := url.Parse(location)
	if perr != nil || locURL.User != nil {
		return "", "", fmt.Errorf("invalid release redirect location %q", location)
	}
	lowerRawPath := strings.ToLower(locURL.RawPath)
	if strings.Contains(locURL.Path, "..") || strings.Contains(locURL.RawPath, "..") ||
		strings.Contains(lowerRawPath, "%2f") || strings.Contains(lowerRawPath, "%5c") {
		return "", "", fmt.Errorf("invalid release redirect location %q", location)
	}
	if locURL.Scheme != "" || locURL.Host != "" {
		if locURL.Host == "" ||
			(locURL.Scheme != "" && !strings.EqualFold(locURL.Scheme, reqURL.Scheme)) ||
			!strings.EqualFold(locURL.Host, reqURL.Host) {
			return "", "", fmt.Errorf("invalid release redirect location %q", location)
		}
	}
	resolved := reqURL.ResolveReference(locURL)
	if !strings.EqualFold(resolved.Scheme, reqURL.Scheme) ||
		!strings.EqualFold(resolved.Host, reqURL.Host) ||
		resolved.User != nil ||
		resolved.RawQuery != "" ||
		resolved.Fragment != "" ||
		!strings.HasPrefix(resolved.Path, "/") {
		return "", "", fmt.Errorf("invalid release redirect location %q", location)
	}
	parts := strings.Split(repoSlug, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid repository slug %q", repoSlug)
	}
	owner, repoName := parts[0], parts[1]
	segs := strings.Split(strings.TrimPrefix(resolved.Path, "/"), "/")
	if len(segs) == 3 && strings.EqualFold(segs[0], owner) && strings.EqualFold(segs[1], repoName) && segs[2] == "releases" {
		return "", "", errWebReleaseNotFound
	}
	if len(segs) == 5 && strings.EqualFold(segs[0], owner) && strings.EqualFold(segs[1], repoName) && segs[2] == "releases" && segs[3] == "tag" {
		tag = segs[4]
		if parseVersion(tag) == nil {
			return "", "", fmt.Errorf("invalid release redirect location %q: invalid tag %q", location, tag)
		}
		htmlURL = reqURL.Scheme + "://" + reqURL.Host + "/" + repoSlug + "/releases/tag/" + url.PathEscape(tag)
		return tag, htmlURL, nil
	}
	return "", "", fmt.Errorf("invalid release redirect location %q", location)
}

func (u *updateManager) buildStandardReleaseMetadata(repoSlug, tag, htmlURL string) *releaseMetadata {
	if htmlURL == "" {
		base := strings.TrimRight(u.downloadBase, "/")
		if base == "" {
			base = defaultGitHubDLBase
		}
		htmlURL = base + "/" + repoSlug + "/releases/tag/" + url.PathEscape(tag)
	}
	names := []string{
		"SHA256SUMS.txt",
		"checksums.txt",
		"collie-linux-amd64",
		"collie-linux-arm64",
		"collie-darwin-arm64",
		"collie-darwin-amd64",
		"collie-windows-amd64.exe",
		"collie-windows-arm64.exe",
	}
	curAsset := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	foundCur := false
	for _, n := range names {
		if n == curAsset {
			foundCur = true
			break
		}
	}
	if !foundCur && curAsset != "" {
		names = append(names, curAsset)
	}
	assets := make([]releaseAsset, 0, len(names))
	for _, n := range names {
		assets = append(assets, releaseAsset{
			Name:        n,
			DownloadURL: u.downloadEndpoint(repoSlug, tag, n),
		})
	}
	return &releaseMetadata{
		TagName: tag,
		Name:    "Collie " + tag,
		HTMLURL: htmlURL,
		Assets:  assets,
	}
}

func (u *updateManager) fetchLatestReleaseViaWebRedirect(ctx context.Context, repoSlug string) (*releaseMetadata, error) {
	endpoint := u.webLatestReleaseEndpoint(repoSlug)
	if err := validateDownloadURL(endpoint, u.allowInsecureURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
	req.Header.Set("Accept", "text/html")
	resp, err := u.noRedirectClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	tag, htmlURL, err := parseLatestReleaseRedirect(req.URL, resp.StatusCode, resp.Header.Get("Location"), repoSlug)
	if err != nil {
		return nil, err
	}
	return u.buildStandardReleaseMetadata(repoSlug, tag, htmlURL), nil
}

func (u *updateManager) fetchReleaseTagViaWeb(ctx context.Context, repoSlug, tag string) (*releaseMetadata, error) {
	base := strings.TrimRight(u.downloadBase, "/")
	if base == "" {
		base = defaultGitHubDLBase
	}
	tagURL := base + "/" + repoSlug + "/releases/tag/" + url.PathEscape(tag)
	if err := validateDownloadURL(tagURL, u.allowInsecureURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tagURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
	req.Header.Set("Accept", "text/html")
	resp, err := u.noRedirectClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("web release tag %s returned HTTP %d", tag, resp.StatusCode)
	}
	return u.buildStandardReleaseMetadata(repoSlug, tag, tagURL), nil
}

func (u *updateManager) resetCacheIfRepoChangedLocked(repoSlug string) {
	if u.repo != repoSlug {
		u.repo = repoSlug
		u.etag = ""
		u.release = nil
		u.sums = nil
		u.sumsTag = ""
		u.lastError = ""
		u.failures = 0
		u.backoffUntil = time.Time{}
		u.notFound = false
		u.stagedTag = ""
		u.stagedPath = ""
		u.stagedSHA = ""
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
	}
}

func (u *updateManager) fetchLatestRelease(ctx context.Context, manual bool) (*releaseMetadata, error) {
	repoSlug := u.effectiveRepo()
	now := u.now()

	u.mu.Lock()
	u.resetCacheIfRepoChangedLocked(repoSlug)
	if !manual && !u.backoffUntil.IsZero() && now.Before(u.backoffUntil) {
		cached := u.release
		u.mu.Unlock()
		return cached, nil
	}
	etag := u.etag
	cached := u.release
	u.mu.Unlock()

	endpoint := u.apiEndpoint("/repos/" + repoSlug + "/releases/latest")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return cached, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
	usedPAT := u.applyGitHubAPIAuth(req)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := u.apiClient(15 * time.Second).Do(req)
	if err != nil {
		u.recordCheckFailure(now, "连接 GitHub 失败："+err.Error(), 0)
		return cached, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		u.mu.Lock()
		u.checkedAt = now
		u.lastError = ""
		u.failures = 0
		u.backoffUntil = time.Time{}
		rel := u.release
		u.mu.Unlock()
		return rel, nil

	case http.StatusOK:
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxReleaseMetaBytes+1))
		if rerr != nil || len(body) > maxReleaseMetaBytes {
			msg := "读取 GitHub Release 响应失败"
			u.recordCheckFailure(now, msg, 0)
			return cached, errors.New(msg)
		}
		var rel releaseMetadata
		if derr := json.Unmarshal(body, &rel); derr != nil {
			msg := "解析 GitHub Release 元数据失败"
			u.recordCheckFailure(now, msg, 0)
			return cached, errors.New(msg)
		}
		rel.TagName = strings.TrimSpace(rel.TagName)
		if parseVersion(rel.TagName) == nil {
			msg := fmt.Sprintf("远端 Release 标签 %q 格式无效", rel.TagName)
			u.recordCheckFailure(now, msg, 0)
			return cached, errors.New(msg)
		}
		newETag := resp.Header.Get("ETag")
		u.mu.Lock()
		u.checkedAt = now
		u.etag = newETag
		if u.sumsTag != rel.TagName {
			u.sums = nil
			u.sumsTag = ""
		}
		u.release = &rel
		u.notFound = false
		u.lastError = ""
		u.failures = 0
		u.backoffUntil = time.Time{}
		u.mu.Unlock()
		return &rel, nil

	case http.StatusNotFound:
		u.mu.Lock()
		u.checkedAt = now
		u.notFound = true
		u.release = nil
		u.etag = ""
		u.sums = nil
		u.sumsTag = ""
		u.lastError = "仓库暂无已发布的 Release"
		u.failures = 0
		u.backoffUntil = now.Add(30 * time.Minute)
		u.mu.Unlock()
		return nil, nil

	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		if resp.StatusCode == http.StatusUnauthorized && !usedPAT {
			msg := fmt.Sprintf("GitHub API 返回异常（HTTP %d）", resp.StatusCode)
			u.recordCheckFailure(now, msg, 0)
			return cached, errors.New(msg)
		}
		fbRel, fbErr := u.fetchLatestReleaseViaWebRedirect(ctx, repoSlug)
		if fbErr == nil {
			u.mu.Lock()
			u.checkedAt = now
			if u.release == nil || u.release.TagName != fbRel.TagName {
				u.etag = ""
				u.release = fbRel
			}
			if u.sumsTag != fbRel.TagName {
				u.sums = nil
				u.sumsTag = ""
			}
			u.notFound = false
			u.lastError = ""
			u.failures = 0
			u.backoffUntil = time.Time{}
			out := u.release
			u.mu.Unlock()
			return out, nil
		}
		if errors.Is(fbErr, errWebReleaseNotFound) {
			u.mu.Lock()
			u.checkedAt = now
			u.notFound = true
			u.release = nil
			u.etag = ""
			u.sums = nil
			u.sumsTag = ""
			u.lastError = "仓库暂无已发布的 Release"
			u.failures = 0
			u.backoffUntil = now.Add(30 * time.Minute)
			u.mu.Unlock()
			return nil, nil
		}
		if resp.StatusCode == http.StatusUnauthorized {
			msg := fmt.Sprintf("GitHub API 鉴权失败（HTTP %d），网页回退失败：%v", resp.StatusCode, fbErr)
			u.recordCheckFailure(now, msg, 0)
			return cached, errors.New(msg)
		}
		wait := githubRetry(resp.Header, now).Sub(now)
		if wait < 10*time.Minute {
			wait = 10 * time.Minute
		}
		if wait > 6*time.Hour {
			wait = 6 * time.Hour
		}
		msg := fmt.Sprintf("GitHub API 限流（HTTP %d），网页回退失败：%v", resp.StatusCode, fbErr)
		u.recordCheckFailure(now, msg, wait)
		return cached, errors.New(msg)

	default:
		msg := fmt.Sprintf("GitHub API 返回异常（HTTP %d）", resp.StatusCode)
		u.recordCheckFailure(now, msg, 0)
		return cached, errors.New(msg)
	}
}

func (u *updateManager) recordCheckFailure(now time.Time, msg string, explicitWait time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checkedAt = now
	u.lastError = msg
	u.failures++
	wait := explicitWait
	if wait <= 0 {
		shift := min(u.failures-1, 6)
		wait = min(5*time.Minute<<shift, 2*time.Hour)
	}
	u.backoffUntil = now.Add(wait)
}

func (u *updateManager) fetchReleaseByTag(ctx context.Context, tag string) (*releaseMetadata, error) {
	if parseVersion(tag) == nil {
		return nil, fmt.Errorf("invalid release tag %q", tag)
	}
	repoSlug := u.effectiveRepo()
	u.mu.Lock()
	if u.repo == repoSlug && u.release != nil && u.release.TagName == tag {
		rel := u.release
		u.mu.Unlock()
		return rel, nil
	}
	u.mu.Unlock()

	endpoint := u.apiEndpoint("/repos/" + repoSlug + "/releases/tags/" + url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
	usedPAT := u.applyGitHubAPIAuth(req)
	resp, err := u.apiClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || (usedPAT && resp.StatusCode == http.StatusUnauthorized) {
		if fbRel, fbErr := u.fetchReleaseTagViaWeb(ctx, repoSlug, tag); fbErr == nil {
			return fbRel, nil
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("查询 Release %s 失败：HTTP %d", tag, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseMetaBytes+1))
	if err != nil || len(body) > maxReleaseMetaBytes {
		return nil, fmt.Errorf("读取 Release %s 响应失败", tag)
	}
	var rel releaseMetadata
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, err
	}
	rel.TagName = strings.TrimSpace(rel.TagName)
	if rel.TagName == "" {
		rel.TagName = tag
	}
	return &rel, nil
}

func (u *updateManager) fetchChecksums(ctx context.Context, rel *releaseMetadata) (map[string]string, error) {
	if rel == nil || parseVersion(rel.TagName) == nil {
		return nil, errors.New("missing release metadata")
	}
	repoSlug := u.effectiveRepo()
	u.mu.Lock()
	if u.repo == repoSlug && u.sumsTag == rel.TagName && len(u.sums) > 0 {
		cp := make(map[string]string, len(u.sums))
		for k, v := range u.sums {
			cp[k] = v
		}
		u.mu.Unlock()
		return cp, nil
	}
	u.mu.Unlock()

	type candidate struct {
		name string
		url  string
	}
	var cands []candidate
	if a, ok := rel.findAsset("SHA256SUMS.txt"); ok && a.DownloadURL != "" {
		cands = append(cands, candidate{"SHA256SUMS.txt", a.DownloadURL})
	} else {
		cands = append(cands, candidate{"SHA256SUMS.txt", u.downloadEndpoint(repoSlug, rel.TagName, "SHA256SUMS.txt")})
	}
	if a, ok := rel.findAsset("checksums.txt"); ok && a.DownloadURL != "" {
		cands = append(cands, candidate{"checksums.txt", a.DownloadURL})
	} else if len(rel.Assets) == 0 {
		cands = append(cands, candidate{"checksums.txt", u.downloadEndpoint(repoSlug, rel.TagName, "checksums.txt")})
	}

	var lastErr error
	for _, cand := range cands {
		if err := validateDownloadURL(cand.url, u.allowInsecureURL); err != nil {
			lastErr = err
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cand.url, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
		resp, err := u.client(30 * time.Second).Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			lastErr = fmt.Errorf("%s 缺失 %s", rel.TagName, cand.name)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("下载 %s 失败：%s", cand.name, resp.Status)
			continue
		}
		sums, perr := parseSHA256Sums(resp.Body)
		resp.Body.Close()
		if perr != nil {
			return nil, fmt.Errorf("%s 格式无效：%w", cand.name, perr)
		}
		u.mu.Lock()
		if u.repo == repoSlug {
			u.sums = sums
			u.sumsTag = rel.TagName
		}
		u.mu.Unlock()
		return sums, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s 缺少 SHA256SUMS.txt，已拒绝安装", rel.TagName)
	}
	return nil, lastErr
}

func stagePathFor(exe, tag string) string {
	safeTag := strings.ReplaceAll(strings.TrimSpace(tag), "/", "_")
	name := ".collie-stage-" + safeTag
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(exe), name)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (u *updateManager) downloadWithCheck(ctx context.Context, primaryURL, fallbackURL, expectedSHA, dstPath string) error {
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if !isValidSHA256Hex(expectedSHA) {
		return errors.New("缺少有效的期望 SHA-256，已拒绝下载安装")
	}
	var urls []string
	if strings.TrimSpace(primaryURL) != "" {
		urls = append(urls, strings.TrimSpace(primaryURL))
	}
	if strings.TrimSpace(fallbackURL) != "" && strings.TrimSpace(fallbackURL) != strings.TrimSpace(primaryURL) {
		urls = append(urls, strings.TrimSpace(fallbackURL))
	}
	if len(urls) == 0 {
		return errors.New("缺少下载地址")
	}
	var lastErr error
	for _, rawURL := range urls {
		if err := validateDownloadURL(rawURL, u.allowInsecureURL); err != nil {
			lastErr = err
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Collie/"+u.currentVersion())
		resp, err := u.client(5 * time.Minute).Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("下载失败：%s", resp.Status)
			continue
		}
		f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			resp.Body.Close()
			return err
		}
		h := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBinaryBytes+1))
		closeErr := f.Close()
		resp.Body.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			if copyErr != nil {
				lastErr = copyErr
			} else {
				lastErr = closeErr
			}
			continue
		}
		if written > maxBinaryBytes {
			_ = os.Remove(dstPath)
			return errors.New("下载文件超过大小限制，已拒绝安装")
		}
		gotSHA := hex.EncodeToString(h.Sum(nil))
		if gotSHA != expectedSHA {
			_ = os.Remove(dstPath)
			return fmt.Errorf("SHA-256 校验失败，已拒绝安装（期望 %s，实际 %s）", expectedSHA, gotSHA)
		}
		return nil
	}
	return lastErr
}

// stageBinary downloads to a sibling file next to exe, strictly verifies
// SHA-256, validates the executable runs, and atomically promotes it to the
// deterministic stage path for reuse across idle retries.
func (u *updateManager) stageBinary(ctx context.Context, tag, primaryURL, fallbackURL, expectedSHA, exe string) (string, error) {
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if !isValidSHA256Hex(expectedSHA) {
		return "", errors.New("缺少有效的期望 SHA-256，已拒绝安装")
	}
	stagePath := stagePathFor(exe, tag)
	if sum, err := fileSHA256(stagePath); err == nil && sum == expectedSHA {
		if verr := u.verifyBinFn(ctx, stagePath, tag); verr == nil {
			return stagePath, nil
		}
		_ = os.Remove(stagePath)
	}
	tmp := stagePath + ".tmp"
	if err := u.downloadWithCheck(ctx, primaryURL, fallbackURL, expectedSHA, tmp); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := u.verifyBinFn(ctx, tmp, tag); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, stagePath); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	u.mu.Lock()
	u.stagedTag = tag
	u.stagedPath = stagePath
	u.stagedSHA = expectedSHA
	u.mu.Unlock()
	return stagePath, nil
}

func (u *updateManager) statusSnapshot() updateStatus {
	policy, customRepo := u.policyAndCustomRepo()
	curVer := u.currentVersion()
	effectiveRepo := u.effectiveRepo()

	u.mu.Lock()
	st := updateStatus{
		Version:            curVer,
		Policy:             policy,
		Repo:               effectiveRepo,
		CustomRepo:         customRepo,
		IsPrivate:          isDevOrPrivateVersion(curVer),
		NotFound:           u.notFound,
		CheckedAt:          u.checkedAt,
		LastError:          u.lastError,
		BackoffUntil:       u.backoffUntil,
		StagedTag:          u.stagedTag,
		PendingIdleRestart: u.pendingIdleRestart,
		IdleBlockReason:    u.idleBlockReason,
		AndroidSyncedTag:   u.androidSyncedTag,
		AndroidError:       u.androidError,
		Outdated:           []string{},
	}
	if u.release != nil {
		st.Latest = u.release.TagName
		st.ReleaseURL = u.release.HTMLURL
		st.ReleaseName = u.release.Name
	}
	if len(u.nodeSync) > 0 {
		st.Nodes = make(map[string]nodeSyncState, len(u.nodeSync))
		for k, v := range u.nodeSync {
			st.Nodes[k] = v
		}
	}
	u.mu.Unlock()

	if st.Latest != "" && outdated(curVer, st.Latest) {
		st.HasUpdate = true
	}
	if u.s != nil && u.s.fleet != nil && st.Latest != "" {
		for _, m := range u.s.fleet.Machines() {
			v := m.Version
			if m.Local {
				v = curVer
			}
			if (m.Local || m.Online) && outdated(v, st.Latest) {
				st.Outdated = append(st.Outdated, m.Name)
			}
		}
	}
	return st
}

func (u *updateManager) syncAndroidIfPresent(ctx context.Context, rel *releaseMetadata, sums map[string]string) androidSyncResult {
	if u.s == nil || rel == nil {
		return androidSyncResult{}
	}
	apkAsset, ok := rel.findAsset(androidAPK)
	if !ok || apkAsset.DownloadURL == "" {
		if isValidSHA256Hex(strings.ToLower(strings.TrimSpace(sums[androidAPK]))) {
			apkAsset = releaseAsset{
				Name:        androidAPK,
				DownloadURL: u.downloadEndpoint(u.effectiveRepo(), rel.TagName, androidAPK),
			}
		} else {
			return androidSyncResult{}
		}
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(sums[androidAPK]))
	if !isValidSHA256Hex(expectedSHA) {
		errMsg := fmt.Sprintf("Release %s 包含 %s，但 SHA256SUMS.txt 缺少有效哈希，已拒绝上架", rel.TagName, androidAPK)
		u.mu.Lock()
		u.androidError = errMsg
		u.mu.Unlock()
		return androidSyncResult{Tag: rel.TagName, Error: errMsg}
	}
	meta, changed, err := u.s.syncAndroidFromRelease(ctx, u.client(5*time.Minute), rel.TagName, rel.Body, apkAsset.DownloadURL, expectedSHA, u.allowInsecureURL)
	if err != nil {
		u.mu.Lock()
		u.androidError = err.Error()
		u.mu.Unlock()
		return androidSyncResult{Tag: rel.TagName, SHA256: expectedSHA, Error: err.Error()}
	}
	u.mu.Lock()
	u.androidSyncedTag = rel.TagName
	u.androidSyncedSHA = meta.SHA256
	u.androidError = ""
	u.mu.Unlock()
	return androidSyncResult{Synced: true, Changed: changed, Tag: rel.TagName, SHA256: meta.SHA256}
}

func (u *updateManager) mirrorFallbackURL(asset string) string {
	nc, ok := loadNodeConfig()
	if !ok || strings.TrimSpace(nc.Hub) == "" {
		return ""
	}
	return strings.TrimRight(nc.Hub, "/") + "/dl/" + url.PathEscape(asset)
}

func (u *updateManager) downloadURLForAsset(rel *releaseMetadata, assetName string) string {
	if a, ok := rel.findAsset(assetName); ok && strings.TrimSpace(a.DownloadURL) != "" {
		return a.DownloadURL
	}
	return u.downloadEndpoint(u.effectiveRepo(), rel.TagName, assetName)
}

func (u *updateManager) syncSingleNode(ctx context.Context, m Machine, rel *releaseMetadata, sums map[string]string, requireIdle, allowPrivate bool) nodeSyncState {
	res := nodeSyncState{
		MachineID: m.ID,
		Name:      m.Name,
		Version:   m.Version,
		Target:    rel.TagName,
		At:        u.now(),
	}
	if !m.Online {
		res.Status = "deferred_busy"
		res.Detail = "节点不在线"
		return res
	}
	if ok, reason := canUpgrade(m.Version, rel.TagName, !requireIdle, allowPrivate); !ok {
		if isDevOrPrivateVersion(m.Version) {
			res.Status = "skipped_private"
		} else {
			res.Status = "up_to_date"
		}
		res.Detail = reason
		return res
	}
	if requireIdle && u.s != nil && u.s.sup != nil {
		if idle, reason := u.s.sup.isMachineIdleForUpdate(m.ID); !idle {
			res.Status = "deferred_busy"
			res.Detail = reason
			return res
		}
	}
	goos, goarch, err := parseOSArch(m.OS)
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	assetName := releaseAssetFor(goos, goarch)
	expectedSHA := strings.ToLower(strings.TrimSpace(sums[assetName]))
	if !isValidSHA256Hex(expectedSHA) {
		res.Status = "error"
		res.Detail = fmt.Sprintf("%s 的 SHA256SUMS.txt 缺少 %s", rel.TagName, assetName)
		return res
	}
	dlURL := u.downloadURLForAsset(rel, assetName)
	client, err := u.s.fleet.Client(m.ID)
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	payload, _ := json.Marshal(updateRequest{
		Version:        rel.TagName,
		DownloadURL:    dlURL,
		ExpectedSHA256: expectedSHA,
		Repo:           u.effectiveRepo(),
		RequireIdle:    requireIdle,
		AllowPrivate:   allowPrivate,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/api/update", bytes.NewReader(payload))
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out struct {
		OK     bool   `json:"ok"`
		Latest bool   `json:"latest"`
		Busy   bool   `json:"busy"`
		Error  string `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	switch {
	case resp.StatusCode == http.StatusConflict || out.Busy:
		res.Status = "deferred_busy"
		res.Detail = firstNonEmpty(out.Error, "节点当前忙碌，已延后升级")
	case resp.StatusCode == http.StatusOK && out.Latest:
		res.Status = "up_to_date"
		res.Detail = "已是最新版本"
	case resp.StatusCode == http.StatusOK && out.OK:
		res.Status = "updated"
		res.Detail = "已校验并下发重启"
	default:
		res.Status = "error"
		res.Detail = firstNonEmpty(out.Error, fmt.Sprintf("节点返回 HTTP %d", resp.StatusCode))
	}
	return res
}

func (u *updateManager) syncNodesToRelease(ctx context.Context, rel *releaseMetadata, sums map[string]string, requireIdle, allowPrivate bool) []nodeSyncState {
	if u.s == nil || u.s.fleet == nil || rel == nil {
		return nil
	}
	var results []nodeSyncState
	for _, m := range u.s.fleet.Machines() {
		if m.Local || !m.Online {
			continue
		}
		st := u.syncSingleNode(ctx, m, rel, sums, requireIdle, allowPrivate)
		u.mu.Lock()
		if u.nodeSync == nil {
			u.nodeSync = map[string]nodeSyncState{}
		}
		u.nodeSync[m.ID] = st
		u.mu.Unlock()
		results = append(results, st)
	}
	return results
}

func (u *updateManager) tryAutoIdleUpgrade(ctx context.Context, rel *releaseMetadata, sums map[string]string) error {
	if rel == nil {
		return nil
	}
	policy, _ := u.policyAndCustomRepo()
	if policy != UpdatePolicyAutoIdle {
		return nil
	}
	curVer := u.currentVersion()
	if ok, reason := canUpgrade(curVer, rel.TagName, false, false); !ok {
		u.mu.Lock()
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
		u.mu.Unlock()
		if isDevOrPrivateVersion(curVer) {
			log.Printf("auto-update skipped: %s", reason)
		}
		return nil
	}
	if !u.applyMu.TryLock() {
		return nil
	}
	restarting := false
	defer func() {
		if !restarting {
			u.applyMu.Unlock()
		}
	}()

	assetName := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	expectedSHA := strings.ToLower(strings.TrimSpace(sums[assetName]))
	if !isValidSHA256Hex(expectedSHA) {
		err := fmt.Errorf("%s 缺少 %s 的有效 SHA-256", rel.TagName, assetName)
		u.mu.Lock()
		u.lastError = err.Error()
		u.mu.Unlock()
		return err
	}
	exe, err := u.exePathFn()
	if err != nil {
		u.mu.Lock()
		u.lastError = "找不到自身可执行文件：" + err.Error()
		u.mu.Unlock()
		return err
	}
	dlURL := u.downloadURLForAsset(rel, assetName)
	stagePath, err := u.stageBinary(ctx, rel.TagName, dlURL, "", expectedSHA, exe)
	if err != nil {
		u.mu.Lock()
		u.lastError = err.Error()
		u.mu.Unlock()
		return err
	}

	if u.s != nil && u.s.sup != nil {
		if idle, reason := u.s.sup.isIdleForAutoUpdate(); !idle {
			u.mu.Lock()
			u.pendingIdleRestart = true
			u.idleBlockReason = reason
			u.mu.Unlock()
			return nil
		}
	}

	// Re-check policy after downloading/staging in case user changed it mid-flight.
	if p, _ := u.policyAndCustomRepo(); p != UpdatePolicyAutoIdle {
		u.mu.Lock()
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
		u.mu.Unlock()
		return nil
	}

	var timerID string
	var release func()
	if u.s != nil && u.s.sup != nil {
		wakeMsg := fmt.Sprintf("Collie 已空闲自动升级 %s → %s 并完成平滑重启，请做简短自检并在必要时汇报。", curVer, rel.TagName)
		if id, terr := u.s.sup.addAutoUpdateRestartTimer(wakeMsg); terr != nil {
			u.mu.Lock()
			u.lastError = "写入重启唤醒钩子失败：" + terr.Error()
			u.mu.Unlock()
			return terr
		} else {
			timerID = id
		}
		var busyReason string
		release, busyReason, err = u.s.sup.drainDeliveriesIfIdle()
		if err != nil {
			_ = u.s.sup.removeTimerByID(timerID)
			return err
		}
		if release == nil {
			_ = u.s.sup.removeTimerByID(timerID)
			u.mu.Lock()
			u.pendingIdleRestart = true
			u.idleBlockReason = busyReason
			u.mu.Unlock()
			return nil
		}
	}

	if err := u.replaceBinFn(stagePath, exe); err != nil {
		if release != nil {
			u.s.sup.st.restart = nil
			u.s.sup.markKVDirtyLocked("restart_deliveries")
			clearErr := u.s.sup.flushSerialLocked()
			release()
			if clearErr != nil {
				log.Printf("clear abandoned restart checkpoint: %v", clearErr)
			}
		}
		if timerID != "" && u.s != nil && u.s.sup != nil {
			_ = u.s.sup.removeTimerByID(timerID)
		}
		u.mu.Lock()
		u.lastError = "替换可执行文件失败：" + err.Error()
		u.mu.Unlock()
		return err
	}

	u.mu.Lock()
	u.pendingIdleRestart = false
	u.idleBlockReason = ""
	u.lastError = ""
	u.mu.Unlock()

	log.Printf("auto-updated %s → %s; restarting", curVer, rel.TagName)
	restarting = true
	delay := u.restartDelay
	restartFn := u.restartFn
	finish := func() {
		restartFn(exe)
		if release != nil {
			release()
		}
		u.applyMu.Unlock()
	}
	if delay <= 0 {
		finish()
	} else {
		go func() {
			time.Sleep(delay)
			finish()
		}()
	}
	return nil
}

func (u *updateManager) runPeriodicCheck(ctx context.Context) error {
	policy, _ := u.policyAndCustomRepo()
	if policy == UpdatePolicyOff {
		u.mu.Lock()
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
		u.mu.Unlock()
		return nil
	}
	rel, err := u.fetchLatestRelease(ctx, false)
	if rel == nil {
		return err
	}
	var sums map[string]string
	_, hasAPK := rel.findAsset(androidAPK)
	needSums := hasAPK || policy == UpdatePolicyAutoIdle
	if needSums {
		sums, err = u.fetchChecksums(ctx, rel)
		if err != nil {
			u.mu.Lock()
			u.lastError = err.Error()
			u.mu.Unlock()
			return err
		}
	}
	if hasAPK {
		_ = u.syncAndroidIfPresent(ctx, rel, sums)
	}
	if policy != UpdatePolicyAutoIdle {
		u.mu.Lock()
		u.pendingIdleRestart = false
		u.idleBlockReason = ""
		u.mu.Unlock()
		return nil
	}
	curVer := u.currentVersion()
	if outdated(curVer, rel.TagName) {
		return u.tryAutoIdleUpgrade(ctx, rel, sums)
	}
	// Hub is already at or ahead of rel.TagName; sync any lagging idle nodes
	// to Hub's running Release (never forcing dev/private nodes).
	if parseVersion(curVer) != nil {
		nodeRel := rel
		nodeSums := sums
		if curVer != rel.TagName {
			if hr, herr := u.fetchReleaseByTag(ctx, curVer); herr == nil && hr != nil {
				if hs, serr := u.fetchChecksums(ctx, hr); serr == nil {
					nodeRel, nodeSums = hr, hs
				}
			} else {
				return nil
			}
		}
		u.syncNodesToRelease(ctx, nodeRel, nodeSums, true, false)
	}
	return nil
}

func (u *updateManager) OnNodeConnected(machineID string) {
	if machineID == "" || u.s == nil || u.s.fleet == nil {
		return
	}
	policy, _ := u.policyAndCustomRepo()
	if policy != UpdatePolicyAutoIdle {
		return
	}
	curVer := u.currentVersion()
	if parseVersion(curVer) == nil {
		return
	}
	m, err := u.s.fleet.machine(machineID)
	if err != nil || !m.Online {
		return
	}
	if ok, _ := canUpgrade(m.Version, curVer, false, false); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rel, err := u.fetchReleaseByTag(ctx, curVer)
	if err != nil {
		return
	}
	sums, err := u.fetchChecksums(ctx, rel)
	if err != nil {
		return
	}
	st := u.syncSingleNode(ctx, *m, rel, sums, true, false)
	u.mu.Lock()
	if u.nodeSync == nil {
		u.nodeSync = map[string]nodeSyncState{}
	}
	u.nodeSync[m.ID] = st
	u.mu.Unlock()
}

func (u *updateManager) tryPendingIdleInstall(ctx context.Context) error {
	u.mu.Lock()
	rel := u.release
	var sums map[string]string
	if rel != nil && u.sumsTag == rel.TagName && len(u.sums) > 0 {
		sums = make(map[string]string, len(u.sums))
		for k, v := range u.sums {
			sums[k] = v
		}
	}
	u.mu.Unlock()
	if rel == nil || len(sums) == 0 {
		return nil
	}
	return u.tryAutoIdleUpgrade(ctx, rel, sums)
}

func (s *Server) runUpdateLoop(ctx context.Context) {
	u := s.updateMgr()
	interval := u.checkInterval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	// Run an initial check shortly after startup so UI reflects status quickly.
	select {
	case <-ctx.Done():
		return
	case <-time.After(15 * time.Second):
	case <-u.wakeCh:
	}
	var lastRemoteCheck time.Time
	runRemote := true
	for ctx.Err() == nil {
		if runRemote {
			_ = u.runPeriodicCheck(ctx)
			lastRemoteCheck = u.now()
		} else {
			_ = u.tryPendingIdleInstall(ctx)
		}
		wait := interval
		u.mu.Lock()
		pending := u.pendingIdleRestart
		u.mu.Unlock()
		if pending {
			wait = autoIdlePollInterval
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-u.wakeCh:
			t.Stop()
			runRemote = true
		case <-t.C:
			u.mu.Lock()
			stillPending := u.pendingIdleRestart
			u.mu.Unlock()
			runRemote = !stillPending || lastRemoteCheck.IsZero() || u.now().Sub(lastRemoteCheck) >= interval
		}
	}
}

// serveReleaseLatest answers GET /dl/latest with the newest release version known
// to this Hub (either its own running version or a newer upstream tag).
func (s *Server) serveReleaseLatest(w http.ResponseWriter, _ *http.Request) {
	best := ""
	if parseVersion(version) != nil {
		best = version
	}
	if up := s.updateMgr().CachedLatestTag(); parseVersion(up) != nil && (best == "" || outdated(best, up)) {
		best = up
	}
	if best == "" {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(best))
}

func (s *Server) getVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.updateMgr().statusSnapshot())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	u := s.updateMgr()
	rel, err := u.fetchLatestRelease(r.Context(), true)
	var android androidSyncResult
	if rel != nil {
		if _, hasAPK := rel.findAsset(androidAPK); hasAPK {
			if sums, serr := u.fetchChecksums(r.Context(), rel); serr == nil {
				android = u.syncAndroidIfPresent(r.Context(), rel, sums)
			} else {
				android = androidSyncResult{Tag: rel.TagName, Error: serr.Error()}
			}
		}
	}
	resp := map[string]any{
		"ok":     err == nil,
		"status": u.statusSnapshot(),
	}
	if android.Tag != "" {
		resp["android"] = android
	}
	if err != nil {
		resp["error"] = err.Error()
		writeJSON(w, http.StatusBadGateway, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleHubUpdate(w http.ResponseWriter, r *http.Request) {
	machine := normalizeRoutedMachine(r.URL.Query().Get("machine"))
	var req updateRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的更新请求体"})
				return
			}
		}
	}
	if machine == "" {
		// Hub self-update (do NOT sync nodes unless explicitly requested).
		syncNodes := false
		if req.SyncNodes != nil {
			syncNodes = *req.SyncNodes
		}
		req.SyncNodes = &syncNodes
		s.applyHubUpdate(w, r, req)
		return
	}
	// Targeted node update over encrypted tunnel.
	u := s.updateMgr()
	m, err := s.fleet.machine(machine)
	if err != nil || !m.Online {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "这台电脑现在不在线（" + machine + "）"})
		return
	}
	var rel *releaseMetadata
	if strings.TrimSpace(req.Version) != "" {
		rel, err = u.fetchReleaseByTag(r.Context(), strings.TrimSpace(req.Version))
	} else {
		rel, err = u.fetchLatestRelease(r.Context(), true)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "查不到目标 Release：" + err.Error()})
		return
	}
	if rel == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "仓库暂无已发布的 Release"})
		return
	}
	sums, err := u.fetchChecksums(r.Context(), rel)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "校验文件获取失败：" + err.Error()})
		return
	}
	res := u.syncSingleNode(r.Context(), *m, rel, sums, req.RequireIdle, req.AllowPrivate)
	u.mu.Lock()
	if u.nodeSync == nil {
		u.nodeSync = map[string]nodeSyncState{}
	}
	u.nodeSync[m.ID] = res
	u.mu.Unlock()
	switch res.Status {
	case "updated":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": rel.TagName, "node": res})
	case "up_to_date":
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": m.Version, "latest": true, "node": res})
	case "deferred_busy":
		writeJSON(w, http.StatusConflict, map[string]any{"error": res.Detail, "busy": true, "node": res})
	case "skipped_private":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": res.Detail, "needs_confirm_private": true, "node": res})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": res.Detail, "node": res})
	}
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	var req updateRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的更新请求体"})
				return
			}
		}
	}
	if req.SyncNodes == nil {
		yes := true
		req.SyncNodes = &yes
	}
	s.applyHubUpdate(w, r, req)
}

func (s *Server) applyHubUpdate(w http.ResponseWriter, r *http.Request, req updateRequest) {
	u := s.updateMgr()
	if !u.applyMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "升级已在进行中，请稍候"})
		return
	}
	restarting := false
	defer func() {
		if !restarting {
			u.applyMu.Unlock()
		}
	}()

	var rel *releaseMetadata
	var err error
	if strings.TrimSpace(req.Version) != "" {
		rel, err = u.fetchReleaseByTag(r.Context(), strings.TrimSpace(req.Version))
	} else {
		rel, err = u.fetchLatestRelease(r.Context(), true)
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "查不到目标 Release：" + err.Error()})
		return
	}
	if rel == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "仓库暂无已发布的 Release"})
		return
	}
	sums, err := u.fetchChecksums(r.Context(), rel)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "校验文件获取失败：" + err.Error()})
		return
	}

	curVer := u.currentVersion()
	allowed, reason := canUpgrade(curVer, rel.TagName, true, req.AllowPrivate)
	if !allowed && isDevOrPrivateVersion(curVer) && !req.AllowPrivate {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":                 reason,
			"needs_confirm_private": true,
			"target":                rel.TagName,
		})
		return
	}

	android := u.syncAndroidIfPresent(r.Context(), rel, sums)
	var nodes []nodeSyncState
	if req.SyncNodes != nil && *req.SyncNodes {
		nodes = u.syncNodesToRelease(r.Context(), rel, sums, true, req.AllowPrivate)
	}

	if !allowed {
		if cmp, ok := compareVersions(curVer, rel.TagName); ok && cmp == 0 {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"version": curVer,
				"latest":  true,
				"nodes":   nodes,
				"android": android,
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   reason,
			"nodes":   nodes,
			"android": android,
		})
		return
	}

	if req.RequireIdle && s.sup != nil {
		if idle, busyReason := s.sup.isIdleForAutoUpdate(); !idle {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":   "当前有活跃任务，已延后重启：" + busyReason,
				"busy":    true,
				"reason":  busyReason,
				"nodes":   nodes,
				"android": android,
			})
			return
		}
	}

	assetName := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	expectedSHA := strings.ToLower(strings.TrimSpace(sums[assetName]))
	if !isValidSHA256Hex(expectedSHA) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":   fmt.Sprintf("%s 的 SHA256SUMS.txt 缺少 %s", rel.TagName, assetName),
			"nodes":   nodes,
			"android": android,
		})
		return
	}
	exe, err := u.exePathFn()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "找不到自己的程序文件：" + err.Error()})
		return
	}
	stagePath, err := u.stageBinary(r.Context(), rel.TagName, u.downloadURLForAsset(rel, assetName), "", expectedSHA, exe)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "更新失败：" + err.Error(), "nodes": nodes, "android": android})
		return
	}

	var timerID string
	var release func()
	if s.sup != nil {
		wakeMsg := fmt.Sprintf("Collie 已升级 %s → %s 并完成平滑重启，请做简短自检并在必要时汇报。", curVer, rel.TagName)
		if id, terr := s.sup.addAutoUpdateRestartTimer(wakeMsg); terr == nil {
			timerID = id
		}
		if req.RequireIdle {
			var busyReason string
			release, busyReason, err = s.sup.drainDeliveriesIfIdle()
			if err != nil {
				_ = s.sup.removeTimerByID(timerID)
				fail(w, err)
				return
			}
			if release == nil {
				_ = s.sup.removeTimerByID(timerID)
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":   "当前有活跃任务，已延后重启：" + busyReason,
					"busy":    true,
					"reason":  busyReason,
					"nodes":   nodes,
					"android": android,
				})
				return
			}
		} else {
			release, err = s.sup.drainDeliveries()
			if err != nil {
				_ = s.sup.removeTimerByID(timerID)
				fail(w, err)
				return
			}
		}
	}

	if err := u.replaceBinFn(stagePath, exe); err != nil {
		if release != nil {
			s.sup.st.restart = nil
			s.sup.markKVDirtyLocked("restart_deliveries")
			clearErr := s.sup.flushSerialLocked()
			release()
			if clearErr != nil {
				log.Printf("clear abandoned restart checkpoint: %v", clearErr)
			}
		}
		if timerID != "" && s.sup != nil {
			_ = s.sup.removeTimerByID(timerID)
		}
		fail(w, err)
		return
	}

	u.mu.Lock()
	u.pendingIdleRestart = false
	u.idleBlockReason = ""
	u.lastError = ""
	u.mu.Unlock()

	log.Printf("updated %s → %s; restarting", curVer, rel.TagName)
	restarting = true
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"from":    curVer,
		"version": rel.TagName,
		"nodes":   nodes,
		"android": android,
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	delay := u.restartDelay
	restartFn := u.restartFn
	finish := func() {
		restartFn(exe)
		if release != nil {
			release()
		}
		u.applyMu.Unlock()
	}
	if delay <= 0 {
		finish()
	} else {
		go func() {
			time.Sleep(delay)
			finish()
		}()
	}
}

// selfUpdate runs on a Node (inside the tunnel) to verify SHA-256 and replace
// the binary in place without interrupting active workers when require_idle is set.
func (s *Server) selfUpdate(w http.ResponseWriter, r *http.Request) {
	u := s.updateMgr()
	if !u.applyMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "升级已在进行中，请稍候"})
		return
	}
	restarting := false
	defer func() {
		if !restarting {
			u.applyMu.Unlock()
		}
	}()

	var req updateRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的节点升级请求"})
				return
			}
		}
	}

	if req.RequireIdle && s.engines != nil && s.engines.ActiveWorkCount() > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "节点当前有活跃任务，已延后升级", "busy": true})
		return
	}

	curVer := u.currentVersion()
	targetTag := strings.TrimSpace(req.Version)
	primaryURL := strings.TrimSpace(req.DownloadURL)
	fallbackURL := strings.TrimSpace(req.FallbackURL)
	expectedSHA := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))

	if primaryURL != "" {
		if parseVersion(targetTag) == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少有效的目标 Release 版本号"})
			return
		}
		if !isValidSHA256Hex(expectedSHA) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少有效的期望 SHA-256，已拒绝安装"})
			return
		}
	} else {
		rel, err := u.fetchLatestRelease(r.Context(), true)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "查不到最新版本：" + err.Error()})
			return
		}
		if rel == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "仓库暂无已发布的 Release"})
			return
		}
		targetTag = rel.TagName
		sums, err := u.fetchChecksums(r.Context(), rel)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "校验文件获取失败：" + err.Error()})
			return
		}
		assetName := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
		expectedSHA = strings.ToLower(strings.TrimSpace(sums[assetName]))
		if !isValidSHA256Hex(expectedSHA) {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("%s 没有 %s 的有效校验值", targetTag, assetName)})
			return
		}
		primaryURL = u.mirrorFallbackURL(assetName)
		fallbackURL = u.downloadURLForAsset(rel, assetName)
		if primaryURL == "" {
			primaryURL = fallbackURL
			fallbackURL = ""
		}
	}

	allowed, reason := canUpgrade(curVer, targetTag, !req.RequireIdle, req.AllowPrivate)
	if !allowed {
		if cmp, ok := compareVersions(curVer, targetTag); ok && cmp == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": curVer, "latest": true})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": reason})
		return
	}

	exe, err := u.exePathFn()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "找不到自己的程序文件：" + err.Error()})
		return
	}
	stagePath, err := u.stageBinary(r.Context(), targetTag, primaryURL, fallbackURL, expectedSHA, exe)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "更新失败：" + err.Error()})
		return
	}

	if req.RequireIdle && s.engines != nil && s.engines.ActiveWorkCount() > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "节点当前有活跃任务，已延后升级", "busy": true})
		return
	}

	if err := u.replaceBinFn(stagePath, exe); err != nil {
		fail(w, err)
		return
	}

	log.Printf("node updated %s → %s; restarting", curVer, targetTag)
	restarting = true
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from": curVer, "version": targetTag})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	delay := u.restartDelay
	restartFn := u.restartFn
	finish := func() {
		restartFn(exe)
		u.applyMu.Unlock()
	}
	if delay <= 0 {
		finish()
	} else {
		go func() {
			time.Sleep(delay)
			finish()
		}()
	}
}
