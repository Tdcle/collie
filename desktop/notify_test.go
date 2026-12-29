package main

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestNotificationText(t *testing.T) {
	for _, size := range []int{64, 256} {
		full := strings.Repeat("中", size-1)
		fit := strings.Repeat("a", size-3) + "🐕"
		short := strings.Repeat("b", size-2)
		for input, want := range map[string]string{full + "!": full, fit + "!": fit, short + "🐕": short, "🐕": "🐕"} {
			dst := make([]uint16, size)
			for i := range dst {
				dst[i] = 1
			}
			copyNotificationText(dst, input)
			end := len(utf16.Encode([]rune(want)))
			if dst[end] != 0 || string(utf16.Decode(dst[:end])) != want {
				t.Fatalf("size %d: %v", size, dst)
			}
		}
	}
}

func TestNotificationBridge(t *testing.T) {
	script := notificationScript("http://localhost:17788/?t=secret#/collie", "desk")
	if strings.Contains(script, "secret") || !strings.Contains(script, "http://localhost:17788") {
		t.Fatal(script)
	}
	if n, ok := decodeNotification([]byte(`{"Token":"desk","Notify":null}`), "desk"); !ok || n != nil {
		t.Fatal("probe should succeed without a balloon")
	}
	for _, hash := range []string{"#/collie", "#/p/%251%40win", "https://example.com", "#/p/", "#/p/a/b"} {
		payload := []byte(`{"Token":"desk","Notify":{"title":"Collie","body":"已完成","hash":"` + hash + `","tag":"t"}}`)
		if _, ok := decodeNotification(payload, "old"); ok {
			t.Fatal("accepted stale token")
		}
		n, ok := decodeNotification(payload, "desk")
		if ok != (hash == "#/collie" || hash == "#/p/%251%40win") || ok && (n.Hash != hash || n.Tag != "t") {
			t.Fatalf("hash %q: %+v, %v", hash, n, ok)
		}
	}
}
