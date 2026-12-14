package collie

import (
	"fmt"
	"slices"
	"strings"
)

// roleMentionHint reads only the human's own text, so quoted messages and
// generated dispatch hints cannot introduce additional role mentions.
func roleMentionHint(text string, roles []RoleProfile) string {
	if len(roles) == 0 {
		return ""
	}
	var matched []int
	for pos := 0; pos < len(text); {
		offset := strings.IndexByte(text[pos:], '@')
		if offset < 0 {
			break
		}
		at := pos + offset
		pos = at + 1
		if at > 0 && isASCIIAlphaNum(rune(text[at-1])) {
			continue
		}
		// Keep the longest matching name without reordering the settings.
		best, length := -1, 0
		for i, role := range roles {
			name := role.Name
			if len(name) <= length || !strings.HasPrefix(text[pos:], name) {
				continue
			}
			end := pos + len(name)
			if end < len(text) && isASCIIAlphaNum(rune(name[len(name)-1])) && isASCIIAlphaNum(rune(text[end])) {
				continue // @front is not a mention inside @frontend
			}
			best, length = i, len(name)
		}
		if best >= 0 {
			pos += length
			if !slices.Contains(matched, best) {
				matched = append(matched, best)
			}
		}
	}
	if len(matched) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Role profile matched from @mention (use `collie spawn --role <name>`):")
	for _, i := range matched {
		role := roles[i]
		fmt.Fprintf(&b, "\n- --role %q ", role.Name)
		role.writeDetails(&b)
	}
	b.WriteByte(']')
	return b.String()
}

func (r RoleProfile) writeDetails(b *strings.Builder) {
	fmt.Fprintf(b, "kind=%s", r.Kind)
	if r.Model != "" {
		fmt.Fprintf(b, " model=%s", r.Model)
	}
	if r.Effort != "" {
		fmt.Fprintf(b, " effort=%s", r.Effort)
	}
	fmt.Fprintf(b, " machine=%s", firstNonEmpty(r.Machine, "auto"))
	if r.Sandbox != "" {
		fmt.Fprintf(b, " sandbox=%s", r.Sandbox)
	}
	if r.PermissionCeiling != "" {
		fmt.Fprintf(b, " ceiling=%s", r.PermissionCeiling)
	}
	if r.Note != "" {
		fmt.Fprintf(b, " note=%q", r.Note)
	}
}
