package reducer

import (
	"regexp"
	"strings"
)

// R2 — redaction. The original output stays untouched on disk; only text that
// is rendered into the digest is redacted. Patterns cover the common secret
// shapes listed in the design (sk-*, ghp_*, AKIA*, password=, Bearer tokens)
// plus a few close relatives.
var (
	reSecretPrefix = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_\-]{10,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})\b`)
	reBearer       = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._\-]{12,}`)
	reBasicAuth    = regexp.MustCompile(`(?i)\b(basic)\s+[A-Za-z0-9+/=]{12,}`)
	reCredsInURL   = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	reAssignSecret = regexp.MustCompile(`(?i)\b(pass(?:word|wd)?|secret|token|api[_-]?key|access[_-]?key)\b(\s*[=:]\s*)(["']?)([^\s"',;]{4,})`)
)

// Redact replaces secret-looking values with ***. It returns the redacted
// string and the number of replacements made. Redact is idempotent.
func Redact(s string) (string, int) {
	hits := 0
	out := reSecretPrefix.ReplaceAllStringFunc(s, func(m string) string {
		hits++
		switch {
		case len(m) > 3 && m[:3] == "sk-":
			return "sk-***"
		case len(m) > 3 && m[:3] == "ghp" || len(m) > 4 && m[:4] == "ghpo" || len(m) > 4 && m[:4] == "ghos" || len(m) > 4 && m[:4] == "ghus" || len(m) > 4 && m[:4] == "ghrs" || len(m) > 4 && m[:4] == "ghur":
			return "gh*_***"
		case len(m) > 11 && m[:11] == "github_pat_":
			return "github_pat_***"
		case len(m) >= 4 && m[:4] == "AKIA":
			return "AKIA***"
		}
		return "***"
	})
	out = reBearer.ReplaceAllStringFunc(out, func(m string) string {
		hits++
		// keep the scheme word ("Bearer") and mask the credential
		i := 0
		for i < len(m) && m[i] != ' ' && m[i] != '\t' {
			i++
		}
		return m[:i] + " ***"
	})
	out = reBasicAuth.ReplaceAllStringFunc(out, func(m string) string {
		hits++
		i := 0
		for i < len(m) && m[i] != ' ' && m[i] != '\t' {
			i++
		}
		return m[:i] + " ***"
	})
	out = reCredsInURL.ReplaceAllStringFunc(out, func(m string) string {
		// Already masked (e.g. "user:***@")? Leave untouched so Redact stays
		// idempotent and reports no extra hit.
		if strings.Contains(m, ":***@") {
			return m
		}
		sub := reCredsInURL.FindStringSubmatch(m)
		if len(sub) >= 2 {
			hits++
			return sub[1] + "***@"
		}
		hits++
		return "://***@"
	})
	out = reAssignSecret.ReplaceAllStringFunc(out, func(m string) string {
		sub := reAssignSecret.FindStringSubmatch(m)
		if len(sub) < 5 {
			return m
		}
		// Do not redact when the value already is a mask.
		if sub[4] == "***" || sub[4] == "" {
			return m
		}
		hits++
		return sub[1] + sub[2] + sub[3] + "***"
	})
	return out, hits
}
