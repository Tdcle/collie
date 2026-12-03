package collie

import (
	"regexp"
	"strings"
)

// bareIPv6URLRe matches a bare URL whose host is a bracketed IPv6 literal,
// e.g. http://[2001:db8:1234:5678::abcd]:8443. Ordinary IPv4 URLs and Markdown
// links are never touched.
var bareIPv6URLRe = regexp.MustCompile(
	`[A-Za-z][A-Za-z0-9+.-]*://\[[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{0,4})+(?:%[^\]\s]+)?\](?::[0-9]{1,5})?(?:/[^\s，。；、）)】\]"'<>]*)?`,
)

// bareIPv6HostRe matches a bare bracketed IPv6 endpoint without a scheme,
// e.g. [2001:db8:1234:5678::abcd]:8443.
var bareIPv6HostRe = regexp.MustCompile(
	`\[[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{0,4})+\](?::[0-9]{1,5})?`,
)

// sanitizeFeishuCardText strips naked IPv6 endpoints from notification text
// before it is rendered into a Feishu card, tidying empty wrapper punctuation
// and leftover whitespace while preserving normal text, IPv4, and Markdown links.
func sanitizeFeishuCardText(s string) string {
	if s == "" {
		return s
	}
	s = bareIPv6URLRe.ReplaceAllString(s, "")
	s = bareIPv6HostRe.ReplaceAllString(s, "")

	for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}, {"【", "】"}, {"[", "]"}} {
		open, close := pair[0], pair[1]
		for {
			oi := strings.Index(s, open)
			if oi < 0 {
				break
			}
			rest := s[oi+len(open):]
			ci := strings.Index(rest, close)
			if ci < 0 {
				break
			}
			inner := strings.TrimSpace(rest[:ci])
			if inner != "" {
				break
			}
			s = s[:oi] + rest[ci+len(close):]
		}
	}

	s = strings.ReplaceAll(s, "（ ", "（")
	s = strings.ReplaceAll(s, " ）", "）")
	s = strings.ReplaceAll(s, "【 ", "【")
	s = strings.ReplaceAll(s, " 】", "】")
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	return strings.TrimSpace(s)
}
