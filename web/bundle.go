package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"sort"
	"sync"
	"time"
)

// AppJSHeader and AppJSFooter wrap the modular web/js/*.js files inside the
// single strict-mode IIFE closure so all hoisted functions and shared lexical
// state keep their exact evaluation order without global pollution or TDZ bugs.
const (
	AppJSHeader = "/* Collie — web console + super-agent. No build step, no framework. */\n(() => {\n  \"use strict\";\n"
	AppJSFooter = "})();\n"
)

// AppJSFiles is the deterministic load order for the modular browser runtime
// assembled into /app.js. Every file is standalone-valid JS (passes `node --check`).
var AppJSFiles = []string{
	"js/00-core-api-auth.js",
	"js/01-sidebar-routing.js",
	"js/02-collie-chat.js",
	"js/02a-composer-project.js",
	"js/03a-panel-loader-notebook.js",
	"js/03b-monitor-eval.js",
	"js/03c-memory-panel.js",
	"js/03d-timers-hooks.js",
	"js/03e-roles-settings-events.js",
	"js/03f-project-github.js",
	"js/04-sessions-quota-devices.js",
	"js/05-agent-conversation-files.js",
	"js/06-input-launcher-boot.js",
}

// AppCSSFiles is the deterministic cascade order for the modular stylesheets
// assembled into /app.css (preserving Alpine Slate visual tokens and cascade).
var AppCSSFiles = []string{
	"css/00-tokens-layout.css",
	"css/01-conversation-composer.css",
	"css/02-panels-overlays.css",
	"css/03-devices-pickers-memory.css",
	"css/04-brain-trajectory-quota.css",
	"css/05-artifacts-reader-lightbox.css",
	"css/06-project-github.css",
}

// AssembleAppJS concatenates AppJSFiles from fsys inside AppJSHeader/AppJSFooter.
func AssembleAppJS(fsys fs.FS) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(AppJSHeader)
	for _, name := range AppJSFiles {
		part, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		buf.Write(part)
	}
	buf.WriteString(AppJSFooter)
	return buf.Bytes(), nil
}

// AssembleAppCSS concatenates AppCSSFiles from fsys in cascade order.
func AssembleAppCSS(fsys fs.FS) ([]byte, error) {
	var buf bytes.Buffer
	for _, name := range AppCSSFiles {
		part, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		buf.Write(part)
	}
	return buf.Bytes(), nil
}

// AppJS returns the assembled embedded /app.js bytes.
func AppJS() []byte {
	b, err := FS.ReadFile("app.js")
	if err != nil {
		panic("web: assemble embedded app.js: " + err.Error())
	}
	return b
}

// AppCSS returns the assembled embedded /app.css bytes.
func AppCSS() []byte {
	b, err := FS.ReadFile("app.css")
	if err != nil {
		panic("web: assemble embedded app.css: " + err.Error())
	}
	return b
}

// BundleFS wraps an embedded web filesystem and exposes virtual app.js and
// app.css files assembled lazily in memory from web/js/*.js and web/css/*.css.
type BundleFS struct {
	raw embed.FS

	jsOnce  sync.Once
	jsBytes []byte
	jsErr   error

	cssOnce  sync.Once
	cssBytes []byte
	cssErr   error
}

var (
	_ fs.FS         = (*BundleFS)(nil)
	_ fs.ReadFileFS = (*BundleFS)(nil)
	_ fs.StatFS     = (*BundleFS)(nil)
	_ fs.ReadDirFS  = (*BundleFS)(nil)
)

func newBundleFS(raw embed.FS) *BundleFS {
	return &BundleFS{raw: raw}
}

func (b *BundleFS) loadVirtual(name string) ([]byte, bool, error) {
	switch name {
	case "app.js":
		b.jsOnce.Do(func() {
			b.jsBytes, b.jsErr = AssembleAppJS(b.raw)
		})
		return b.jsBytes, true, b.jsErr
	case "app.css":
		b.cssOnce.Do(func() {
			b.cssBytes, b.cssErr = AssembleAppCSS(b.raw)
		})
		return b.cssBytes, true, b.cssErr
	default:
		return nil, false, nil
	}
}

func (b *BundleFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		entries, err := b.ReadDir(".")
		if err != nil {
			return nil, err
		}
		info, err := fs.Stat(b.raw, ".")
		if err != nil {
			return nil, err
		}
		return &bundleRootDir{info: info, entries: entries}, nil
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &bundleFile{
			Reader: bytes.NewReader(data),
			info:   bundleFileInfo{name: name, size: int64(len(data))},
		}, nil
	}
	return b.raw.Open(name)
}

func (b *BundleFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "read", Path: name, Err: err}
		}
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}
	return b.raw.ReadFile(name)
}

func (b *BundleFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
		}
		return bundleFileInfo{name: name, size: int64(len(data))}, nil
	}
	return fs.Stat(b.raw, name)
}

func (b *BundleFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	entries, err := b.raw.ReadDir(name)
	if err != nil {
		return nil, err
	}
	if name != "." {
		return entries, nil
	}
	merged := make([]fs.DirEntry, 0, len(entries)+2)
	has := map[string]bool{}
	for _, e := range entries {
		merged = append(merged, e)
		has[e.Name()] = true
	}
	for _, virt := range []string{"app.css", "app.js"} {
		if has[virt] {
			continue
		}
		data, _, err := b.loadVirtual(virt)
		if err != nil {
			return nil, err
		}
		merged = append(merged, bundleFileInfo{name: virt, size: int64(len(data))})
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Name() < merged[j].Name() })
	return merged, nil
}

// bundleFile satisfies fs.File, io.ReadSeeker, and io.ReaderAt so
// http.FileServerFS supports Range requests (206 Partial Content) natively.
type bundleFile struct {
	*bytes.Reader
	info bundleFileInfo
}

var (
	_ fs.File       = (*bundleFile)(nil)
	_ io.ReadSeeker = (*bundleFile)(nil)
	_ io.ReaderAt   = (*bundleFile)(nil)
)

func (f *bundleFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *bundleFile) Close() error               { return nil }

type bundleFileInfo struct {
	name string
	size int64
}

func (fi bundleFileInfo) Name() string               { return fi.name }
func (fi bundleFileInfo) Size() int64                { return fi.size }
func (fi bundleFileInfo) Mode() fs.FileMode          { return 0444 }
func (fi bundleFileInfo) ModTime() time.Time         { return time.Time{} }
func (fi bundleFileInfo) IsDir() bool                { return false }
func (fi bundleFileInfo) Sys() any                   { return nil }
func (fi bundleFileInfo) Type() fs.FileMode          { return 0 }
func (fi bundleFileInfo) Info() (fs.FileInfo, error) { return fi, nil }

type bundleRootDir struct {
	info    fs.FileInfo
	entries []fs.DirEntry
	offset  int
}

var _ fs.ReadDirFile = (*bundleRootDir)(nil)

func (d *bundleRootDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *bundleRootDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: errors.New("is a directory")}
}
func (d *bundleRootDir) Close() error { return nil }
func (d *bundleRootDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rem := len(d.entries) - d.offset
	if n <= 0 {
		out := make([]fs.DirEntry, rem)
		copy(out, d.entries[d.offset:])
		d.offset = len(d.entries)
		return out, nil
	}
	if rem == 0 {
		return nil, io.EOF
	}
	if n > rem {
		n = rem
	}
	out := make([]fs.DirEntry, n)
	copy(out, d.entries[d.offset:d.offset+n])
	d.offset += n
	return out, nil
}

// AssetCache is scoped to one immutable embedded build. Missing paths are
// never cached. Each representation has its own strong content validator.
type AssetCache struct {
	fsys   fs.FS
	assets sync.Map
}

type Asset struct {
	raw        *Representation
	compressed func() *Representation
}

type Representation struct {
	Data []byte
	ETag string
}

func NewAssetCache(fsys fs.FS) *AssetCache { return &AssetCache{fsys: fsys} }

func representation(data []byte) *Representation {
	sum := sha256.Sum256(data)
	return &Representation{Data: data, ETag: `"` + hex.EncodeToString(sum[:8]) + `"`}
}

func (c *AssetCache) Lookup(name string) *Asset {
	if cached, ok := c.assets.Load(name); ok {
		return cached.(*Asset)
	}
	data, err := fs.ReadFile(c.fsys, name)
	if err != nil {
		return nil
	}
	asset := &Asset{raw: representation(data)}
	asset.compressed = sync.OnceValue(func() *Representation {
		var buf bytes.Buffer
		w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return nil
		}
		if _, err = w.Write(data); err != nil {
			return nil
		}
		if err = w.Close(); err != nil {
			return nil
		}
		return representation(buf.Bytes())
	})
	actual, _ := c.assets.LoadOrStore(name, asset)
	return actual.(*Asset)
}

// Select falls back to the original bytes if compression fails.
func (a *Asset) Select(compress bool) (*Representation, bool) {
	if compress {
		if gz := a.compressed(); gz != nil {
			return gz, true
		}
	}
	return a.raw, false
}
