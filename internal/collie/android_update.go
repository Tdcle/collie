package collie

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	androidDir      = "client-updates/android"
	androidAPK      = "collie-android.apk"
	androidMeta     = "latest.json"
	androidPrevious = ".previous.apk"
	androidURL      = "/api/client/android/apk"
	androidMaxSize  = 64 << 20
)

type androidRelease struct {
	Available   bool      `json:"available"`
	VersionCode int       `json:"version_code"`
	VersionName string    `json:"version_name"`
	SHA256      string    `json:"sha256"`
	Size        int64     `json:"size"`
	Notes       string    `json:"notes"`
	UpdatedAt   time.Time `json:"updated_at"`
	DownloadURL string    `json:"download_url"`
}

// Scope even symlink resolution to the Hub, then to the update directory.
// Neither the multipart filename nor any request path is used on disk.
func (s *Server) androidRoot(create bool) (*os.Root, error) {
	if s.sup == nil || s.sup.dir == "" {
		return nil, os.ErrNotExist
	}
	hub, err := os.OpenRoot(s.sup.dir)
	if err != nil {
		return nil, err
	}
	defer hub.Close()
	for _, path := range []string{"client-updates", androidDir} {
		if create {
			if err := hub.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		info, err := hub.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, os.ErrInvalid
		}
	}
	return hub.OpenRoot(androidDir)
}

// latest.json is the commit point. After an interrupted replacement only,
// check whether the previous APK still belongs to the committed metadata.
func androidRecover(dir *os.Root, meta androidRelease) error {
	prev, err := dir.Open(androidPrevious)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, prev)
	prev.Close()
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) == meta.SHA256 {
		return dir.Rename(androidPrevious, androidAPK)
	}
	return dir.Remove(androidPrevious)
}

func androidCurrent(dir *os.Root) (meta androidRelease, err error) {
	data, err := dir.ReadFile(androidMeta)
	if errors.Is(err, os.ErrNotExist) {
		return meta, nil
	}
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, err
	}
	if digest, err := hex.DecodeString(meta.SHA256); err != nil || len(digest) != sha256.Size || !meta.Available {
		return meta, os.ErrInvalid
	}
	return meta, androidRecover(dir, meta)
}

func (s *Server) androidSnapshot() (androidRelease, *os.File, error) {
	s.androidMu.Lock()
	defer s.androidMu.Unlock()
	dir, err := s.androidRoot(false)
	if err != nil {
		return androidRelease{}, nil, err
	}
	defer dir.Close()
	meta, err := androidCurrent(dir)
	if err != nil {
		return meta, nil, err
	}
	if !meta.Available {
		return meta, nil, os.ErrNotExist
	}
	f, err := dir.Open(androidAPK)
	if err != nil {
		return meta, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != meta.Size {
		f.Close()
		return meta, nil, os.ErrInvalid
	}
	// The open descriptor pins this generation even during a slow download.
	return meta, f, nil
}

func (s *Server) androidLatest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	meta, f, err := s.androidSnapshot()
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, 200, map[string]bool{"available": false})
		return
	}
	if err != nil {
		http.Error(w, "cannot read Android release", 500)
		return
	}
	f.Close()
	writeJSON(w, 200, meta)
}

func (s *Server) androidDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	meta, f, err := s.androidSnapshot()
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "cannot read Android release", 500)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="collie-android.apk"`)
	w.Header().Set("X-Content-SHA256", meta.SHA256)
	w.Header().Set("ETag", strconv.Quote(meta.SHA256))
	http.ServeContent(w, r, androidAPK, meta.UpdatedAt, f)
}

func readAndroidForm(r *http.Request, dst *os.File) (androidRelease, error) {
	meta := androidRelease{Available: true, DownloadURL: androidURL}
	mr, err := r.MultipartReader()
	if err != nil {
		return meta, err
	}
	seen := make(map[string]bool)
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return meta, err
		}
		key := p.FormName()
		if seen[key] {
			return meta, os.ErrInvalid
		}
		seen[key] = true
		if key == "apk" {
			var magic [4]byte
			if _, err := io.ReadFull(p, magic[:]); err != nil {
				return meta, err
			}
			if p.FileName() == "" || string(magic[:]) != "PK\x03\x04" {
				return meta, os.ErrInvalid
			}
			h := sha256.New()
			src := io.MultiReader(strings.NewReader(string(magic[:])), p)
			meta.Size, err = io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, androidMaxSize+1))
			if err != nil {
				return meta, err
			}
			if meta.Size > androidMaxSize {
				return meta, &http.MaxBytesError{Limit: androidMaxSize}
			}
			meta.SHA256 = hex.EncodeToString(h.Sum(nil))
			continue
		}
		data, err := io.ReadAll(io.LimitReader(p, 8193))
		if err != nil {
			return meta, err
		}
		if len(data) > 8192 || !utf8.Valid(data) {
			return meta, os.ErrInvalid
		}
		value := strings.TrimSpace(string(data))
		switch key {
		case "version_code":
			code, err := strconv.ParseUint(value, 10, 31)
			if err != nil || code == 0 {
				return meta, os.ErrInvalid
			}
			meta.VersionCode = int(code)
		case "version_name":
			if len(value) > 128 {
				return meta, os.ErrInvalid
			}
			meta.VersionName = value
		case "notes":
			meta.Notes = value
		default:
			return meta, os.ErrInvalid
		}
	}
	if meta.Size == 0 || meta.VersionCode == 0 || meta.VersionName == "" {
		return meta, os.ErrInvalid
	}
	return meta, nil
}

func (s *Server) commitAndroid(dir *os.Root, tmp string, meta *androidRelease) error {
	s.androidMu.Lock()
	defer s.androidMu.Unlock()
	old, err := androidCurrent(dir)
	if err != nil {
		return err
	}
	meta.UpdatedAt = time.Now().UTC()
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	j := tmp + ".json"
	out, err := dir.OpenFile(j, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(j)
	_, err = out.Write(data)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	saved := false
	if old.Available {
		err = dir.Rename(androidAPK, androidPrevious)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		saved = err == nil
	}
	if err = dir.Rename(tmp, androidAPK); err == nil {
		err = dir.Rename(j, androidMeta)
	}
	if err != nil {
		if saved {
			_ = dir.Rename(androidPrevious, androidAPK)
		} else {
			_ = dir.Remove(androidAPK)
		}
		return err
	}
	_ = dir.Remove(androidPrevious)
	return nil
}

func (s *Server) androidPublish(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(cookieName); err == nil && crossSite(r) {
		http.Error(w, "cross-site publish denied", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, androidMaxSize+(128<<10))
	dir, err := s.androidRoot(true)
	if err != nil {
		http.Error(w, "cannot open Android update directory", 500)
		return
	}
	defer dir.Close()
	tmp := "." + rand.Text() + ".tmp"
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		http.Error(w, "cannot stage APK", 500)
		return
	}
	defer dir.Remove(tmp)
	meta, err := readAndroidForm(r, out)
	closeErr := out.Close()
	if err != nil {
		var limit *http.MaxBytesError
		var disk *os.PathError
		switch {
		case errors.As(err, &limit):
			http.Error(w, "APK exceeds 64 MiB", 413)
		case errors.As(err, &disk):
			http.Error(w, "cannot write APK", 500)
		default:
			http.Error(w, "expected apk, positive version_code, version_name and optional notes", 400)
		}
		return
	}
	if closeErr != nil || s.commitAndroid(dir, tmp, &meta) != nil {
		http.Error(w, "cannot publish APK", 500)
		return
	}
	writeJSON(w, 200, meta)
}

func androidVersionCodeFromTag(tag string) int {
	p := parseVersion(tag)
	if p == nil {
		return 0
	}
	code := p[0]*1_000_000 + p[1]*1_000 + p[2]
	if code <= 0 {
		return 0
	}
	return code
}

func clipUTF8(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

// syncAndroidFromRelease downloads collie-android.apk from a GitHub Release,
// verifies its ZIP magic and SHA-256 against SHA256SUMS.txt, and atomically
// stages it into <hubDir>/client-updates/android/ using latest.json as commit point.
func (s *Server) syncAndroidFromRelease(ctx context.Context, client *http.Client, tag, notes, apkURL, expectedSHA string, allowInsecure bool) (androidRelease, bool, error) {
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if !isValidSHA256Hex(expectedSHA) {
		return androidRelease{}, false, fmt.Errorf("missing or invalid SHA-256 for %s", androidAPK)
	}
	if err := validateDownloadURL(apkURL, allowInsecure); err != nil {
		return androidRelease{}, false, err
	}
	if client == nil {
		return androidRelease{}, false, errors.New("missing HTTP client for Android OTA sync")
	}

	var cur androidRelease
	s.androidMu.Lock()
	if curDir, err := s.androidRoot(false); err == nil {
		if m, merr := androidCurrent(curDir); merr == nil {
			cur = m
		}
		curDir.Close()
	}
	s.androidMu.Unlock()

	if cur.Available && strings.EqualFold(cur.SHA256, expectedSHA) {
		return cur, false, nil
	}
	if cur.Available && cur.VersionName != "" && parseVersion(tag) != nil {
		curTag := "v" + strings.TrimPrefix(cur.VersionName, "v")
		if outdated(tag, curTag) {
			return cur, false, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apkURL, nil)
	if err != nil {
		return androidRelease{}, false, err
	}
	req.Header.Set("User-Agent", "Collie-Hub/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return androidRelease{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return androidRelease{}, false, fmt.Errorf("下载 %s：%s", androidAPK, resp.Status)
	}

	dir, err := s.androidRoot(true)
	if err != nil {
		return androidRelease{}, false, err
	}
	defer dir.Close()
	tmp := "." + rand.Text() + ".tmp"
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return androidRelease{}, false, err
	}
	defer dir.Remove(tmp)

	var magic [4]byte
	if _, err := io.ReadFull(resp.Body, magic[:]); err != nil {
		out.Close()
		return androidRelease{}, false, fmt.Errorf("读取 %s 失败：%w", androidAPK, err)
	}
	if string(magic[:]) != "PK\x03\x04" {
		out.Close()
		return androidRelease{}, false, fmt.Errorf("%s 不是有效的 APK/ZIP 文件", androidAPK)
	}
	h := sha256.New()
	src := io.MultiReader(strings.NewReader(string(magic[:])), resp.Body)
	size, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(src, androidMaxSize+1))
	closeErr := out.Close()
	if err != nil {
		return androidRelease{}, false, err
	}
	if closeErr != nil {
		return androidRelease{}, false, closeErr
	}
	if size > androidMaxSize {
		return androidRelease{}, false, fmt.Errorf("%s exceeds 64 MiB", androidAPK)
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if gotSHA != expectedSHA {
		return androidRelease{}, false, fmt.Errorf("%s SHA-256 校验失败（期望 %s，实际 %s）", androidAPK, expectedSHA, gotSHA)
	}

	versionCode := androidVersionCodeFromTag(tag)
	if versionCode <= 0 {
		versionCode = 1
	}
	if cur.Available && versionCode <= cur.VersionCode {
		versionCode = cur.VersionCode + 1
	}
	meta := androidRelease{
		Available:   true,
		VersionCode: versionCode,
		VersionName: strings.TrimPrefix(tag, "v"),
		SHA256:      expectedSHA,
		Size:        size,
		Notes:       clipUTF8(notes, 4096),
		DownloadURL: androidURL,
	}
	if err := s.commitAndroid(dir, tmp, &meta); err != nil {
		return androidRelease{}, false, err
	}
	return meta, true, nil
}
