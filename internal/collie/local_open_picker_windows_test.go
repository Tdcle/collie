package collie

import (
	"context"
	"encoding/json"
	"flag"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLocalPickerCOMLayout(t *testing.T) {
	const ptr = unsafe.Sizeof(uintptr(0))
	var d fileOpenDialogVtbl
	var s shellItemVtbl
	if unsafe.Sizeof(fileOpenDialog{}) != ptr || unsafe.Sizeof(shellItem{}) != ptr ||
		unsafe.Sizeof(d) != 29*ptr || unsafe.Sizeof(s) != 8*ptr || unsafe.Sizeof(windows.GUID{}) != 16 {
		t.Fatal("unexpected COM interface or vtable size")
	}
	for _, tc := range []struct {
		name         string
		offset, slot uintptr
	}{
		{"Release", unsafe.Offsetof(d.Release), 2},
		{"Show", unsafe.Offsetof(d.Show), 3},
		{"SetOptions", unsafe.Offsetof(d.SetOptions), 9},
		{"GetOptions", unsafe.Offsetof(d.GetOptions), 10},
		{"SetFolder", unsafe.Offsetof(d.SetFolder), 12},
		{"GetResult", unsafe.Offsetof(d.GetResult), 20},
		{"Close", unsafe.Offsetof(d.Close), 23},
		{"IShellItem.Release", unsafe.Offsetof(s.Release), 2},
		{"IShellItem.GetDisplayName", unsafe.Offsetof(s.GetDisplayName), 5},
	} {
		if tc.offset != tc.slot*ptr {
			t.Errorf("%s at %d, want slot %d", tc.name, tc.offset, tc.slot)
		}
	}
	if hrCancelled != 0x80070000|uint32(windows.ERROR_CANCELLED) {
		t.Fatal("wrong ERROR_CANCELLED HRESULT")
	}
}

var testNativePicker = flag.Bool("native-picker", false, "exercise the Windows directory picker on an interactive desktop")

// Opt in on an interactive desktop. Send WM_COMMAND only to the test
// process's own dialog on the picker STA, never to the foreground app.
func TestLocalPickerNative(t *testing.T) {
	if !*testNativePicker {
		t.Skip("requires an interactive Windows desktop")
	}
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	home := t.TempDir()
	dir := filepath.Join(home, "选择目录")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{Home: home})
	post := pickerUser32.NewProc("PostMessageW")
	for _, tc := range []struct {
		name    string
		command uintptr
	}{
		{"confirm", 1}, // IDOK
		{"cancel", 2},  // IDCANCEL
		{"disconnect", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			r := localPickRequest(`{"initial_dir":"~/选择目录"}`).WithContext(ctx)
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.ServeHTTP(w, r)
			}()
			tick := time.NewTicker(250 * time.Millisecond)
			defer tick.Stop()
			sent := false
			for !sent {
				select {
				case <-done:
					t.Fatalf("dialog exited early: %d %s", w.Code, w.Body)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-tick.C:
				}
				p := activePicker.Load()
				if p == nil {
					continue
				}
				var info windows.GUIThreadInfo
				info.Size = uint32(unsafe.Sizeof(info))
				if windows.GetGUIThreadInfo(p.thread, &info) != nil || info.Active == 0 {
					continue
				}
				var pid uint32
				tid, _ := windows.GetWindowThreadProcessId(info.Active, &pid)
				var class [32]uint16
				_, _ = windows.GetClassName(info.Active, &class[0], int32(len(class)))
				if pid != uint32(os.Getpid()) || tid != p.thread || windows.UTF16ToString(class[:]) != "#32770" {
					continue
				}
				if tc.command == 0 {
					cancel()
				} else if ok, _, err := post.Call(uintptr(info.Active), 0x111, tc.command, 0); ok == 0 {
					t.Fatal(err)
				}
				sent = true
			}
			<-done
			if tc.command == 0 {
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
					if localPickerMu.TryLock() {
						localPickerMu.Unlock()
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatal("dialog remained open after disconnect")
			}
			var got map[string]any
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["cancelled"] != (tc.command == 2) {
				t.Fatalf("got %d %s", w.Code, w.Body)
			}
			path, _ := got["path"].(string)
			if tc.command == 1 && !strings.EqualFold(path, dir) || tc.command == 2 && len(got) != 1 {
				t.Fatalf("unexpected native result %s", w.Body)
			}
		})
	}
}
