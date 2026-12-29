//go:build !windows

package collie

func desktopNotify(string, *localNotification) bool { return false }
