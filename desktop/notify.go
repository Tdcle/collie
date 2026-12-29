package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf16"
)

type notification struct {
	Title, Body, Hash, Tag string
}

// Only the configured top-level page gets the per-launch bridge token.
func notificationScript(target, token string) string {
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	origin, _ := json.Marshal(u.Scheme + "://" + u.Host)
	return fmt.Sprintf("if (window === top && location.origin === new URL(%s).origin) window.collieDesktopToken = %q;", origin, token)
}

func decodeNotification(payload []byte, token string) (*notification, bool) {
	var msg struct {
		Token  string
		Notify *notification
	}
	if token == "" || json.Unmarshal(payload, &msg) != nil || msg.Token != token {
		return nil, false
	}
	n := msg.Notify
	if n == nil {
		return nil, true // /_local/info probe
	}
	pane, isPane := strings.CutPrefix(n.Hash, "#/p/")
	if n.Hash != "#/collie" && (!isPane || pane == "" || strings.ContainsAny(pane, "/?#\r\n\x00")) {
		return nil, false
	}
	return n, n.Title != "" && n.Body != "" && !strings.ContainsRune(n.Title+n.Body, 0)
}

// Reserve the terminating NUL and never split a UTF-16 surrogate pair.
func copyNotificationText(dst []uint16, s string) {
	out := dst[:0]
	for _, r := range s {
		if len(out)+utf16.RuneLen(r) >= len(dst) {
			break
		}
		out = utf16.AppendRune(out, r)
	}
	dst[len(out)] = 0
}
