package collie

import "testing"

func TestWindowsFileNamespace(t *testing.T) {
	for _, raw := range []string{`C:relative`, `C:\work\a.md:stream`, `\\?\C:\work\a.md`, `\\host\share\file`} {
		if validFileName(raw, expandIn(`C:\work`, raw)) {
			t.Errorf("accepted %q", raw)
		}
	}
	if !validFileName(`D:\work\a.md`, `D:\work\a.md`) {
		t.Error("absolute drive path rejected")
	}
}
