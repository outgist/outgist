// Package digest turns reducer findings into a deterministic, token-budgeted
// Markdown-style digest and verifies the 8 "must keep" facts contract.
package digest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/outgist/outgist/internal/reducer"
	"github.com/outgist/outgist/internal/token"
)

// Input is everything the renderer needs to produce a digest.
type Input struct {
	RunID        string
	Cmd          string
	ExitCode     int
	DurationMs   int64
	RawBytes     int64
	RawLines     int
	EstRawTokens int
	Findings     *reducer.Findings
	Budget       int
	Note         string // e.g. timeout note
}

// Facts is the machine-checkable record of the 8 must-keep facts.
type Facts struct {
	RunID         string   `json:"run_id"`
	ExitCode      int      `json:"exit_code"`
	FirstError    string   `json:"first_error,omitempty"`
	Locations     []string `json:"locations,omitempty"`
	SummaryLine   string   `json:"summary_line,omitempty"`
	Cmd           string   `json:"cmd"`
	DurationMs    int64    `json:"duration_ms"`
	RawBytes      int64    `json:"raw_bytes"`
	RawLines      int      `json:"raw_lines"`
	RecallHintOK  bool     `json:"recall_hint"`
	OmittedMarker bool     `json:"omitted_marker"`
}

// Output is the rendered digest plus metadata.
type Output struct {
	Body          string
	DigestBytes   int
	DigestTokens  int
	Facts         Facts
	FactsMissing  []string
	OmittedLines  int
	HiddenItems   int
	RedactHits    int
	BudgetRealloc bool
	ShownFailures int
	Sections      []string
}

// ---- number formatting helpers (shared by renderer and verifier) ----

func humanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f := float64(n)
	units := []string{"KB", "MB", "GB", "TB"}
	for _, u := range units {
		f /= 1024
		if f < 1024 {
			if f >= 100 {
				return fmt.Sprintf("%.0f %s", f, u)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
	}
	return fmt.Sprintf("%.1f PB", f/1024)
}

func commaInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func humanTokens(n int64) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 1000000:
		v := float64(n) / 1000
		if v >= 100 {
			return fmt.Sprintf("%.0fk", v)
		}
		return trimZero(fmt.Sprintf("%.1fk", v))
	default:
		return trimZero(fmt.Sprintf("%.1fM", float64(n)/1000000))
	}
}

func trimZero(s string) string {
	s = strings.Replace(s, ".0k", "k", 1)
	s = strings.Replace(s, ".0M", "M", 1)
	return s
}

func formatDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	m := ms / 60000
	s := (ms % 60000) / 1000
	return fmt.Sprintf("%dm%02ds", m, s)
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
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

// formatLoc renders a file:line reference, truncating overly long paths from
// the left so the line number is always preserved.
func formatLoc(file string, line int) string {
	f := strings.TrimSpace(strings.ReplaceAll(file, `\`, "/"))
	const maxFile = 58
	if rs := []rune(f); len(rs) > maxFile {
		f = "…" + string(rs[len(rs)-maxFile+1:])
	}
	if line > 0 {
		if f == "" {
			return fmt.Sprintf("line %d", line)
		}
		return f + ":" + strconv.Itoa(line)
	}
	return f
}

var reLocInText = regexp.MustCompile(`([A-Za-z]:[\\/][^\s:()]+|[\w./\\-]+\.[A-Za-z0-9]{1,6}):(\d+)`)

// firstLocation returns the first file:line found in structured findings, or
// extracted from the first error line as a fallback.
func firstLocation(f *reducer.Findings) string {
	if f == nil {
		return ""
	}
	if f.Tests != nil {
		for _, fl := range f.Tests.Failures {
			if fl.File != "" && fl.Line > 0 {
				return formatLoc(fl.File, fl.Line)
			}
		}
	}
	for _, g := range f.Diags {
		for _, it := range g.Items {
			if it.File != "" && it.Line > 0 {
				return formatLoc(it.File, it.Line)
			}
		}
	}
	if m := reLocInText.FindStringSubmatch(f.FirstError); m != nil {
		if n, err := strconv.Atoi(m[2]); err == nil {
			return formatLoc(m[1], n)
		}
	}
	return ""
}

func buildFacts(in Input, summary, firstErr string) Facts {
	fa := Facts{
		RunID:       in.RunID,
		ExitCode:    in.ExitCode,
		FirstError:  firstErr,
		SummaryLine: summary,
		Cmd:         in.Cmd,
		DurationMs:  in.DurationMs,
		RawBytes:    in.RawBytes,
		RawLines:    in.RawLines,
	}
	if loc := firstLocation(in.Findings); loc != "" {
		fa.Locations = []string{loc}
	}
	return fa
}

// Verify checks that every applicable fact is present in the rendered body.
// It returns the names of missing fact groups (nil when all are present).
func Verify(body string, f Facts) []string {
	var missing []string
	add := func(name string) { missing = append(missing, name) }

	if !strings.Contains(body, fmt.Sprintf("exit %d", f.ExitCode)) {
		add("exit_code")
	}
	if f.FirstError != "" && !strings.Contains(body, f.FirstError) {
		add("first_error")
	}
	if len(f.Locations) > 0 && !strings.Contains(body, f.Locations[0]) {
		add("location")
	}
	if f.SummaryLine != "" && !strings.Contains(body, f.SummaryLine) {
		add("summary_line")
	}
	if !strings.Contains(body, formatDuration(f.DurationMs)) {
		add("duration")
	}
	if !strings.Contains(body, "[outgist "+f.RunID+"]") {
		add("run_id")
	}
	if !strings.Contains(body, "outgist recall "+f.RunID) {
		add("recall_hint")
	}
	if !strings.Contains(body, "\nomitted  ") {
		add("omitted_marker")
	}
	if !strings.Contains(body, humanBytes(f.RawBytes)) || !strings.Contains(body, commaInt(int64(f.RawLines))) {
		add("bytes_lines")
	}
	return missing
}

// estimateTokens is a tiny alias to keep render.go readable.
func estimateTokens(s string) int { return token.Estimate(s) }
