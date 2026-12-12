package collie

import (
	"path/filepath"
	"syscall"
)

// Reject junctions and other reparse points, including the project root.
// Explicit owner reads are separate and may follow an intentional link.
func safeFileComponents(p string) bool {
	for ; filepath.Dir(p) != p; p = filepath.Dir(p) {
		name, err := syscall.UTF16PtrFromString(p)
		if err != nil {
			return false
		}
		flags, err := syscall.GetFileAttributes(name)
		if err == nil && flags&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
	}
	return true
}
