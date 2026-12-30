package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// readFile lets the web app preview or download a file an agent mentions or
// produces (reports, PDFs, spreadsheets, archives, charts, markdown, HTML),
// read-only. Bytes go out as an opaque download unless ?as=html or ?as=pdf is
// requested; ?as=html renders inside a strict opaque-origin CSP sandbox.
const (
	fileTextMax              = 1 << 20
	fileHTMLMax              = 5 << 20
	fileArtifactMax          = 100 << 20
	filePreviewDefault       = 64 << 10
	filePreviewExposeHeaders = "X-Collie-Web, X-File-Kind, X-File-Size, X-File-Path, X-File-Name, X-File-Version, X-File-ModTime, X-File-Mime, X-File-Binary, X-File-Truncated, X-File-Offset, X-File-Length, X-File-Slices"
	htmlSandboxCSP           = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; base-uri 'none'; form-action 'none'"
)

func boolHeader(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func previewMimeType(p, kind string, sample []byte) string {
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(p, "\\", "/")))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".tsv":
		return "text/tab-separated-values; charset=utf-8"
	case ".json", ".jsonl":
		return "application/json; charset=utf-8"
	case ".yaml", ".yml":
		return "text/yaml; charset=utf-8"
	case ".toml":
		return "application/toml"
	case ".txt", ".log":
		return "text/plain; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".pdf":
		return "application/pdf"
	}
	if ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			return m
		}
	}
	if kind == "binary" {
		return "application/octet-stream"
	}
	if len(sample) > 0 {
		return http.DetectContentType(sample[:min(len(sample), 512)])
	}
	if kind == "text" {
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

func isHTMLPath(p string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	ext := strings.ToLower(path.Ext(s))
	return ext == ".html" || ext == ".htm"
}

func setHTMLSandboxHeaders(h http.Header) {
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Del("Content-Disposition")
	h.Set("Content-Security-Policy", htmlSandboxCSP)
	h.Set("Cache-Control", "no-store")
}

func attachmentDisposition(p string) string {
	name := baseOfPath(p)
	if name == "" || name == "." || name == "/" {
		name = "download"
	}
	var ascii strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			ascii.WriteByte(c)
		} else {
			ascii.WriteByte('_')
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "download"
	}
	return `attachment; filename="` + fallback + `"; filename*=UTF-8''` + strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}

func classifyArtifactExt(p string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.ReplaceAll(p, "\\", "/")), "."))
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico":
		return "image"
	case "pdf":
		return "pdf"
	case "mp4", "mov", "webm", "m4v":
		return "video"
	case "md", "markdown":
		return "markdown"
	case "csv", "tsv":
		return "csv"
	case "doc", "docx", "xls", "xlsx", "ppt", "pptx":
		return "office"
	case "zip", "tar", "gz", "tgz", "7z", "rar":
		return "archive"
	case "txt", "log", "json", "jsonl", "yaml", "yml", "toml", "xml", "tex", "bib", "py", "go", "js", "ts", "tsx", "jsx", "css", "html", "htm", "sh", "ps1", "sql", "c", "cpp", "h", "rs", "java", "ipynb":
		return "text"
	default:
		return ""
	}
}

// A browser on another hub cannot attach its bearer header to a native download.
// Accept it in a form body, then route only the authenticated GET to the node.
func (s *Server) browserDownload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, 400, map[string]any{"error": "无效下载请求"})
		return
	}
	q := url.Values{"download": {"1"}, "path": {r.PostForm.Get("path")}, "machine": {r.PostForm.Get("machine")}}
	for _, key := range []string{"direct", "version"} {
		if value := r.PostForm.Get(key); value != "" {
			q.Set(key, value)
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/api/file?"+q.Encode(), nil)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "无效下载请求"})
		return
	}
	req.Header.Set("Authorization", "Bearer "+r.PostForm.Get("token"))
	s.auth(s.routed(s.readFile)).ServeHTTP(w, req)
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	raw := q.Get("path")
	if len(raw) >= 3 && raw[0] == '/' && isAlpha(raw[1]) && raw[2] == ':' {
		raw = raw[1:] // "/C:/foo" from file:///C:/foo
	}
	as := q.Get("as")
	isDownload := q.Get("download") == "1"
	isPreview := q.Get("preview") == "1"
	p := s.expand(raw)
	if !isDownload && !isPreview && as == "html" && (!isHTMLPath(raw) || !isHTMLPath(p)) {
		writeJSON(w, 400, map[string]any{"error": "仅支持直接打开 .html 或 .htm 文件"})
		return
	}
	// Browser and master credentials are owners. The node only accepts
	// requests on its authenticated Hub tunnel. Never infer direct access
	// from a path, a Markdown link or a report supplied by an agent.
	if !validFileName(raw, p) {
		writeJSON(w, 400, map[string]any{"error": "文件路径或盘符无效"})
		return
	}
	roots := []string{s.home}
	if s.node {
		roots = append(roots, q["project_root"]...)
	} else {
		roots = append(roots, s.fileProjectRoots("")...)
	}
	f, err := openBoundFile(p, roots, q.Get("direct") == "1")
	if err != nil {
		status, msg := 403, "文件不在允许目录内，或目标包含不安全的链接"
		if errors.Is(err, os.ErrNotExist) {
			status, msg = 404, "找不到这个文件"
		}
		writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeJSON(w, 400, map[string]any{"error": "仅支持普通文件"})
		return
	}
	version := fmt.Sprintf("%x-%x", fi.ModTime().UnixNano(), fi.Size())
	w.Header().Set("Cache-Control", "no-store")
	if want := q.Get("version"); want != "" && want != version {
		writeJSON(w, 409, map[string]any{"error": "文件已更新，请重新打开"})
		return
	}
	extKind := classifyArtifactExt(p)
	video := extKind == "video" && classifyArtifactExt(raw) == "video"
	if isDownload && fi.Size() > fileArtifactMax && !video {
		writeJSON(w, 413, map[string]any{"error": "文件超过 100 MB，无法通过网页直接下载"})
		return
	}

	if q.Get("meta") == "1" {
		kind := extKind
		if kind == "" {
			var probe [512]byte
			n, _ := f.Read(probe[:])
			if bytes.IndexByte(probe[:n], 0) >= 0 {
				kind = "binary"
			} else {
				kind = "text"
			}
		}
		writeJSON(w, 200, map[string]any{
			"ok": true, "version": version, "slices": true,
			"kind": kind,
			"size": fi.Size(),
			"name": baseOfPath(p),
			"path": s.tilde(p),
		})
		return
	}

	if isDownload {
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", attachmentDisposition(p))
		h.Set("Content-Security-Policy", "sandbox")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Kind", "download")
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		// A tunnel FIN closes the read half. A write waiting for yamux's
		// receive window still needs a deadline to wake up on cancellation.
		ctrl := http.NewResponseController(w)
		done := make(chan struct{})
		stop := context.AfterFunc(r.Context(), func() {
			defer close(done)
			ctrl.SetWriteDeadline(time.Now())
		})
		defer func() {
			if !stop() {
				<-done
			}
		}()
		io.CopyN(w, f, fi.Size())
		return
	}

	if isPreview {
		limit := int64(filePreviewDefault)
		rawLimit := ""
		switch {
		case q.Has("limit"):
			rawLimit = q.Get("limit")
		case q.Has("max_bytes"):
			rawLimit = q.Get("max_bytes")
		}
		if rawLimit != "" {
			n, err := strconv.ParseInt(rawLimit, 10, 64)
			if err != nil || n < 1 || n > fileTextMax {
				writeJSON(w, 400, map[string]any{"error": "无效的文件片段"})
				return
			}
			limit = n
		}
		var offset int64
		if q.Has("offset") {
			n, err := strconv.ParseInt(q.Get("offset"), 10, 64)
			if err != nil || n < 0 || n > fi.Size() {
				writeJSON(w, 400, map[string]any{"error": "无效的文件偏移"})
				return
			}
			offset = n
		}
		knownBinary := extKind == "image" || extKind == "pdf" || extKind == "video" || extKind == "office" || extKind == "archive"
		var b []byte
		kind := extKind
		isBinary := knownBinary
		if !knownBinary {
			if offset > 0 {
				if _, err := f.Seek(offset, io.SeekStart); err != nil {
					writeJSON(w, 400, map[string]string{"error": "无法定位文件"})
					return
				}
			}
			var rerr error
			b, rerr = io.ReadAll(io.LimitReader(f, limit))
			if rerr != nil {
				writeJSON(w, 500, map[string]string{"error": "文件读取失败"})
				return
			}
			if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
				kind = "binary"
				isBinary = true
				b = nil
			} else if kind == "" {
				kind = "text"
			}
		}
		mimeType := previewMimeType(p, kind, b)
		truncated := offset+int64(len(b)) < fi.Size()
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", attachmentDisposition(p))
		h.Set("Content-Security-Policy", "sandbox")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Length", strconv.Itoa(len(b)))
		h.Set("X-File-Kind", kind)
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		h.Set("X-File-Name", url.PathEscape(baseOfPath(p)))
		h.Set("X-File-Version", version)
		h.Set("X-File-ModTime", fi.ModTime().UTC().Format(time.RFC3339Nano))
		h.Set("X-File-Mime", mimeType)
		h.Set("X-File-Binary", boolHeader(isBinary))
		h.Set("X-File-Truncated", boolHeader(truncated))
		h.Set("X-File-Offset", strconv.FormatInt(offset, 10))
		h.Set("X-File-Length", strconv.Itoa(len(b)))
		h.Set("X-File-Slices", "1")
		if h.Get("Access-Control-Expose-Headers") != "" {
			h.Set("Access-Control-Expose-Headers", filePreviewExposeHeaders)
		}
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Write(b)
		return
	}

	if video {
		writeJSON(w, 400, map[string]any{"error": "请下载视频原件"})
		return
	}

	if as == "html" {
		b, _ := io.ReadAll(io.LimitReader(f, fileHTMLMax))
		if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
			writeJSON(w, 400, map[string]any{"error": "这个文件不是有效的 HTML 文本"})
			return
		}
		h := w.Header()
		setHTMLSandboxHeaders(h)
		h.Set("X-File-Kind", "html")
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		w.Write(b)
		return
	}

	limit := int64(fileTextMax)
	if as == "image" || as == "pdf" {
		limit = fileArtifactMax
	}
	if as != "image" && as != "pdf" && q.Has("limit") {
		n, err := strconv.ParseInt(q.Get("limit"), 10, 64)
		offset, offsetErr := strconv.ParseInt(q.Get("offset"), 10, 64)
		if q.Has("offset") && offsetErr != nil {
			writeJSON(w, 400, map[string]string{"error": "无效的文件偏移"})
			return
		}
		if err != nil || n < 1 || n > fileTextMax || offset < 0 || offset > fi.Size() {
			writeJSON(w, 400, map[string]any{"error": "无效的文件片段"})
			return
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			writeJSON(w, 400, map[string]string{"error": "无法定位文件"})
			return
		}
		limit = n
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "文件读取失败"})
		return
	}

	kind := "text"
	switch {
	case as == "image":
		kind = "image"
	case as == "pdf" || extKind == "pdf":
		kind = "pdf"
	case bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0:
		if extKind != "" && extKind != "text" && extKind != "markdown" && extKind != "csv" {
			kind = extKind
		} else {
			kind = "binary"
		}
		b = nil
	case extKind == "csv" || extKind == "markdown":
		kind = extKind
	}

	if (kind == "image" || kind == "pdf") && fi.Size() > limit {
		kind, b = "binary", nil
	}

	fname := strings.ReplaceAll(baseOfPath(p), `"`, "")
	if fname == "" {
		fname = "download"
	}
	h := w.Header()
	if as == "pdf" && kind == "pdf" && len(b) > 0 {
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Disposition", `inline; filename="`+url.PathEscape(fname)+`"`)
	} else {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", attachmentDisposition(p))
		h.Set("Content-Security-Policy", "sandbox")
	}
	h.Set("Cache-Control", "no-store")
	h.Set("X-File-Kind", kind)
	h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
	h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
	// Validate the exact representation only after access and version checks.
	// A same-size replacement can retain the original modification time.
	if kind == "image" && extKind == "image" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		etag := fmt.Sprintf("\"%x\"", sha256.Sum256(b))
		h.Set("ETag", etag)
		h.Set("Cache-Control", "private, max-age=300, must-revalidate")
		h.Add("Vary", "Authorization, Cookie")
		for _, line := range r.Header.Values("If-None-Match") {
			for _, tag := range strings.Split(line, ",") {
				tag = strings.TrimSpace(tag)
				if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
		h.Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodHead {
			return
		}
	}
	w.Write(b)
}

func (s *Server) fileProjectRoots(machine string) []string {
	if s.sup == nil || s.sup.db == nil {
		return nil
	}
	var roots []string
	for _, p := range s.snapshotProjects() {
		if p.Machine == machine && p.HostApp == "" {
			roots = append(roots, p.Cwd)
			roots = append(roots, p.Roots...)
		}
	}
	return roots
}

func validFileName(raw, p string) bool {
	if raw == "" || !filepath.IsAbs(p) {
		return false
	}
	if runtime.GOOS != "windows" {
		return !isWindowsPath(raw)
	}
	// No UNC, device namespaces, drive-relative names or NTFS alternate streams.
	name := strings.ReplaceAll(raw, "/", `\`)
	if strings.HasPrefix(name, `\\`) {
		return false
	}
	if len(name) > 1 && name[1] == ':' {
		if len(name) < 3 || !isAlpha(name[0]) || name[2] != '\\' {
			return false
		}
		name = name[2:]
	}
	return !strings.Contains(name, ":") && len(filepath.VolumeName(p)) == 2
}

// Include the effective Collie data directory as well as the conventional
// location, even when COLLIE_HOME points elsewhere.
func secretRoots(home string) []string {
	roots := []string{filepath.Join(collieDir(), "secrets")}
	if home != "" {
		if dir := filepath.Join(home, ".collie", "secrets"); dir != roots[0] {
			roots = append(roots, dir)
		}
	}
	return roots
}

// Resolve the longest existing prefix too, so a new path below a linked
// secrets directory cannot bypass directory creation checks.
func resolvedFilePath(path string) string {
	for current := path; ; current = filepath.Dir(current) {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			rel, err := filepath.Rel(current, path)
			if err == nil {
				return filepath.Join(real, rel)
			}
		}
		if filepath.Dir(current) == current {
			return path
		}
	}
}

func secretPath(home, p string) bool {
	path, err := filepath.Abs(p)
	if err != nil {
		return true
	}
	var real string
	for _, dir := range secretRoots(home) {
		root, err := filepath.Abs(dir)
		if err != nil {
			return true
		}
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return true
		}
		if _, err := os.Lstat(root); os.IsNotExist(err) {
			continue
		}
		if real == "" {
			real = resolvedFilePath(path)
		}
		if rel, err := filepath.Rel(resolvedFilePath(root), real); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// Compare the open file by identity as well, including hard links and
// Windows short names.
func secretFile(home string, info os.FileInfo) bool {
	for _, dir := range secretRoots(home) {
		if pat, err := os.Stat(filepath.Join(dir, patFile)); err == nil && os.SameFile(info, pat) {
			return true
		}
	}
	return false
}

func openBoundFile(p string, roots []string, direct bool) (*os.File, error) {
	home := ""
	if len(roots) > 0 {
		home = roots[0]
	}
	if secretPath(home, p) {
		return nil, os.ErrPermission
	}
	f, err := openWorkspaceFile(p, roots, direct)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || secretFile(home, info) || secretPath(home, p) {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}

// os.Root keeps resolution relative to an open directory even if a
// component is swapped between validation and open. Check the handle too.
func openWorkspaceFile(p string, roots []string, direct bool) (*os.File, error) {
	if direct {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, os.ErrPermission
		}
		return os.Open(p)
	}
	for _, rawRoot := range roots {
		if rawRoot == "" {
			continue
		}
		root := expandIn(roots[0], rawRoot)
		rel, err := filepath.Rel(root, p)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		if !safeFileComponents(p) {
			return nil, os.ErrPermission
		}
		if root != roots[0] {
			real, err := filepath.EvalSymlinks(root)
			if err != nil || real != root {
				return nil, os.ErrPermission
			}
		}
		dir, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		fi, err := dir.Stat(rel)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, os.ErrPermission
		}
		return dir.Open(rel)
	}
	return nil, os.ErrPermission
}
