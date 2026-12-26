package reducer

import (
	"regexp"
	"strings"
)

// R4 — duplicate folding. Lines that are equal after replacing volatile tokens
// (numbers, hex values, UUIDs, progress percentages) are folded into their
// first occurrence with a repetition count.
const (
	maxDedupeKeys   = 20000
	maxDupTextRunes = 240
)

var (
	reUUIDKey = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	reHexKey  = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	reWarnKey = regexp.MustCompile(`(?i)\b(warn|warning|deprecat|deprecated|ignored)\b`)
	reErrKey  = regexp.MustCompile(`(?i)\b(error|exception|fatal|failed|failure|panic)\b`)
)

// replaceDigitRuns replaces every run of ASCII digits (with an optional single
// decimal part) by "<n>". It is a hand-written scanner instead of a regexp
// because this runs on every line of possibly huge outputs.
func replaceDigitRuns(s string) string {
	// Fast path: no digits at all.
	hasDigit := false
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			hasDigit = true
			break
		}
	}
	if !hasDigit {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		if c >= '0' && c <= '9' {
			j := i + 1
			for j < n && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j+1 < n && s[j] == '.' && s[j+1] >= '0' && s[j+1] <= '9' {
				j += 2
				for j < n && s[j] >= '0' && s[j] <= '9' {
					j++
				}
			}
			b.WriteString("<n>")
			i = j
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// DedupeKey maps a line to a template key so lines differing only in numbers,
// timestamps, ids or durations collide. It is idempotent.
func DedupeKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	hasDigit := false
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			hasDigit = true
			break
		}
	}
	if !hasDigit {
		if !strings.ContainsAny(s, " \t") {
			return s
		}
		return strings.Join(strings.Fields(s), " ")
	}
	if strings.Count(s, "-") >= 4 && len(s) >= 32 {
		s = reUUIDKey.ReplaceAllString(s, "<uuid>")
	}
	if strings.Contains(s, "0x") || strings.Contains(s, "0X") {
		s = reHexKey.ReplaceAllString(s, "<hex>")
	}
	s = replaceDigitRuns(s)
	return strings.Join(strings.Fields(s), " ")
}

type dupEntry struct {
	key      string
	text     string
	count    int
	first    int
	category int // 0 = other, 1 = warning, 2 = error
}

func (p *Pipeline) dedupeFeed(clean, low string, no int) {
	if p.dedupe == nil {
		p.dedupe = make(map[string]*dupEntry)
	}
	key := DedupeKey(clean)
	if key == "" {
		return
	}
	if e, ok := p.dedupe[key]; ok {
		e.count++
		return
	}
	if len(p.dedupe) >= maxDedupeKeys {
		return
	}
	cat := 0
	switch {
	case reWarnKey.MatchString(low):
		cat = 1
		if reErrKey.MatchString(low) {
			cat = 2
		}
	case reErrKey.MatchString(low):
		cat = 2
	}
	p.dedupe[key] = &dupEntry{key: key, text: truncateRunes(clean, maxDupTextRunes), count: 1, first: no, category: cat}
}

func (p *Pipeline) finishDedupe() {
	if len(p.dedupe) == 0 {
		return
	}
	var dups []DupLine
	folded := 0
	for _, e := range p.dedupe {
		if e.count < 2 {
			continue
		}
		folded += e.count - 1
		dups = append(dups, DupLine{Text: e.text, Count: e.count, FirstLine: e.first, Category: e.category})
	}
	// Sort: warnings/errors first, then by count desc, then first line asc.
	// Stable deterministic order required for reproducible digests.
	for i := 1; i < len(dups); i++ {
		for j := i; j > 0; j-- {
			if lessDup(dups[j], dups[j-1]) {
				dups[j], dups[j-1] = dups[j-1], dups[j]
			} else {
				break
			}
		}
	}
	if len(dups) > 12 {
		dups = dups[:12]
	}
	p.f.Dupes = dups
	p.f.DupFolded = folded
}

func lessDup(a, b DupLine) bool {
	if a.Category != b.Category {
		return a.Category > b.Category
	}
	if a.Count != b.Count {
		return a.Count > b.Count
	}
	return a.FirstLine < b.FirstLine
}

func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}
