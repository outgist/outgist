// Package encoding normalises command output for terminal display and digest
// generation. It detects UTF-8 vs GBK (common on Chinese Windows), strips ANSI
// escape sequences and resolves carriage-return overwrite animations.
package encoding

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// maxRunes caps a single normalised line. Longer lines are truncated with a
// visible marker so the digest budget cannot be blown up by minified bundles.
const maxRunes = 2000

// ansiRe matches CSI sequences, OSC sequences and two-byte ESC sequences.
var ansiRe = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// DecodeLine converts one raw line to UTF-8. Valid UTF-8 is kept as is; other
// byte sequences are decoded as GBK (a superset of GB2312/GB18030 for most
// practical Windows console output). Invalid bytes that GBK cannot decode are
// replaced with U+FFFD.
func DecodeLine(raw []byte) string {
	b := bytes.TrimSuffix(raw, []byte{'\r'})
	if utf8.Valid(b) {
		s := string(b)
		return strings.TrimPrefix(s, "\ufeff")
	}
	dec, err := simplifiedchinese.GBK.NewDecoder().Bytes(b)
	if err == nil && len(dec) > 0 {
		return strings.TrimPrefix(string(dec), "\ufeff")
	}
	return strings.ToValidUTF8(string(b), "\ufffd")
}

// StripANSI removes terminal escape sequences.
func StripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	return ansiRe.ReplaceAllString(s, "")
}

// ResolveCR applies carriage-return overwrite semantics: for "10%\r50%\r100%"
// only the final state "100%" is kept.
func ResolveCR(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	parts := strings.Split(s, "\r")
	for i := len(parts) - 1; i >= 0; i-- {
		if strings.TrimSpace(parts[i]) != "" {
			return parts[i]
		}
	}
	return ""
}

// Sanitize makes a line safe for display: strips ANSI, resolves CR overwrites,
// removes other control characters, trims trailing whitespace. It does not
// truncate long lines and is idempotent.
func Sanitize(s string) string {
	s = StripANSI(s)
	s = ResolveCR(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteRune(r)
		case r == utf8.RuneError:
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			// Drop remaining C0 controls and DEL.
		case r == 0xfeff:
			// Drop BOM.
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimRight(b.String(), " \t")
}

// Normalize applies Sanitize and caps the line at maxRunes runes. The boolean
// result reports whether the line was truncated.
func Normalize(s string) (string, bool) {
	s = Sanitize(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i] + " ...[line truncated]", true
		}
		n++
	}
	return s, false
}

// GBKEncode encodes a UTF-8 string to GBK. It is used by tests and doctor.
func GBKEncode(s string) ([]byte, error) {
	return simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
}

// IsAllASCII reports whether b contains only ASCII bytes.
func IsAllASCII(b []byte) bool {
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
