package collie

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// An empty path with no error means the user cancelled the dialog.
type localDirPicker func(ctx context.Context, initialDir string) (string, error)

var localPickerMu sync.Mutex

func (lo *localOpenHandler) handlePickDir(w http.ResponseWriter, r *http.Request) {
	if !lo.authorizeLocalPost(w, r) {
		return
	}
	if lo.pickDir == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "directory picker unsupported on this platform"})
		return
	}
	var req struct {
		InitialDir string `json:"initial_dir"`
	}
	if !readLocalBody(w, r, &req, true) {
		return
	}
	if !localPickerMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "已有文件夹选择框打开，请先关闭它"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	// The worker owns the lock until the native dialog has actually closed,
	// even if the HTTP client disconnects while the shell is busy.
	go func() {
		dir, err := normalizeLocalPath(req.InitialDir, lo.cfg.Home, false)
		if err == nil {
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				dir = ""
			}
		}
		var res result
		if ctx.Err() == nil {
			res.path, res.err = lo.pickDir(ctx, dir)
		}
		localPickerMu.Unlock()
		done <- res
	}()

	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "选择文件夹超时"})
	case ctx.Err() != nil:
		return
	case res.err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": res.err.Error()})
	case res.path == "":
		writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
	case !filepath.IsAbs(res.path):
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "选择结果不是绝对路径"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"path": res.path, "cancelled": false})
	}
}
