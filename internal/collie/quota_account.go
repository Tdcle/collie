package collie

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// Accept only a bare email from a known field. Never search arbitrary credential
// bytes for an address or expose a failed decode as a diagnostic.
var quotaEmailPattern = regexp.MustCompile(`^[a-zA-Z0-9_+%'-]+(\.[a-zA-Z0-9_+%'-]+)*@[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)+$`)

func quotaEmail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 254 || !quotaEmailPattern.MatchString(s) {
		return ""
	}
	return s
}

// This unverified claim is for display only. Driver scope and authentication
// must never depend on it.
func codexQuotaEmail(tokens json.RawMessage) string {
	var t struct {
		IDToken string `json:"id_token"`
	}
	if json.Unmarshal(tokens, &t) != nil {
		return ""
	}
	parts := strings.SplitN(t.IDToken, ".", 4)
	if len(parts) != 3 || parts[0] == "" || len(parts[1]) > 64<<10 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	var claims struct {
		Email string `json:"email"`
	}
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return quotaEmail(claims.Email)
}

func agyQuotaEmail(data []byte) string {
	var login struct {
		IDTokenEmail string `json:"id_token_email"`
		Email        string `json:"email"`
	}
	if json.Unmarshal(data, &login) != nil {
		return ""
	}
	return quotaEmail(firstNonEmpty(login.IDTokenEmail, login.Email))
}

func (s *Server) agyCLIAccountLabel() string {
	// The Windows credential blob is UTF-8 JSON. Prefer the active platform
	// credential over any leftover file from a previous login.
	for _, cred := range agyPlatformCredentials() {
		if agyBlobNonEmpty(cred.Blob) {
			return agyQuotaEmail(cred.Blob)
		}
	}
	if s.home == "" {
		return ""
	}
	for _, file := range agyCredentialFiles {
		if data, _ := readAgyCredentialFile(s.home, file); data != nil {
			return agyQuotaEmail(data)
		}
	}
	return ""
}
