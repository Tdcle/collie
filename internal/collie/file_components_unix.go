//go:build !windows

package collie

// os.Root resolves symlinks within the directory on Unix.
func safeFileComponents(string) bool { return true }
