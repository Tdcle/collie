package collie

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Only these sizing hints cross the Hub/Node boundary. Never forward raw
// RouterArgs or config.toml (which can include credentials).
type codexLimits struct {
	Profile string `json:"profile,omitempty"`
	Window  int    `json:"window,omitempty"`
	Compact int    `json:"compact,omitempty"`
}

func (c *codexLimits) set(key, value string) {
	v := strings.Trim(strings.TrimSpace(value), `"'`)
	switch strings.Trim(strings.TrimSpace(key), `"'`) {
	case "profile":
		c.Profile = v
	case "model_context_window", "model_auto_compact_token_limit":
		for i, ch := range v {
			if ch == '_' && (i == 0 || i+1 == len(v) || v[i-1] < '0' || v[i-1] > '9' || v[i+1] < '0' || v[i+1] > '9') {
				return
			}
		}
		n, err := strconv.Atoi(strings.ReplaceAll(v, "_", ""))
		if err != nil || !validContextWindowTokens(n) {
			return
		}
		if strings.Contains(key, "auto_compact") {
			c.Compact = n
		} else {
			c.Window = n
		}
	}
}

func codexWindowArgs(args []string) (c codexLimits) {
	for i := 0; i < len(args); i++ {
		flag, value, has := strings.Cut(args[i], "=")
		switch flag {
		case "--":
			return c
		case "-p", "--profile", "-c", "--config":
			if !has {
				if i+1 >= len(args) {
					return c
				}
				i++
				value = args[i]
			}
			if flag == "-p" || flag == "--profile" {
				c.set("profile", value)
			} else if k, v, ok := strings.Cut(value, "="); ok {
				c.set(k, v)
			}
		}
	}
	return c
}

func (c codexLimits) override(o codexLimits) codexLimits {
	if validContextWindowTokens(o.Window) {
		c.Window = o.Window
	}
	if validContextWindowTokens(o.Compact) {
		c.Compact = o.Compact
	}
	return c
}

// Read the top level and active profile only, without interpreting unrelated
// provider/project tables or array entries. CLI overrides are per field.
func codexWindowConfig(home string, cli codexLimits) codexLimits {
	f, err := os.Open(filepath.Join(home, "config.toml"))
	if err != nil {
		return cli
	}
	defer f.Close()
	const limit = 256 << 10
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return cli
	}
	var top codexLimits
	profiles := map[string]codexLimits{}
	section := ""
	for _, raw := range strings.Split(strings.TrimPrefix(string(b), "\uFEFF"), "\n") {
		line, _, _ := strings.Cut(raw, "#")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if section != "" {
			key = section + "." + key
		}
		if rest, ok := strings.CutPrefix(key, "profiles."); ok {
			i := strings.LastIndexByte(rest, '.')
			if i <= 0 {
				continue
			}
			name := strings.Trim(strings.TrimSpace(rest[:i]), `"'`)
			p := profiles[name]
			p.set(rest[i+1:], val)
			profiles[name] = p
		} else {
			top.set(key, val)
		}
	}
	if cli.Profile != "" {
		top.Profile = cli.Profile
	}
	return top.override(profiles[top.Profile]).override(cli)
}

func (c codexLimits) apply(u ctxUsage) ctxUsage {
	if u.Window <= 0 {
		u.Window = c.Window
	}
	if validContextWindowTokens(c.Compact) && (u.Window <= 0 || c.Compact <= u.Window) {
		u.AutoCompactWindow = c.Compact
	}
	return u
}
