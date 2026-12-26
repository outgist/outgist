// Package stats aggregates run history into totals, compression statistics
// and markdown reports.
package stats

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/outgist/outgist/internal/store"
)

// Summary is the aggregate over a set of runs.
type Summary struct {
	Runs              int
	DigestRuns        int
	PassThroughRuns   int
	RawRuns           int
	ErrorRuns         int
	RawBytes          int64
	DigestBytes       int64
	SavedBytes        int64
	RawTokens         int64
	DigestTokens      int64
	SavedTokens       int64
	SavedTokenRuns    int64
	MedianCut         float64 // 0..1 over digest runs
	MedianDigestToken int
	P95DigestToken    int
	Kinds             map[string]int
	Since             time.Time
}

// Aggregate computes a Summary from runs (already filtered by time if needed).
func Aggregate(runs []store.Run) Summary {
	s := Summary{Kinds: map[string]int{}}
	var ratios []float64
	var toks []int
	for _, r := range runs {
		switch r.Mode {
		case "error":
			s.ErrorRuns++
			continue
		}
		s.Runs++
		s.RawBytes += r.RawBytes
		s.DigestBytes += r.DigestBytes
		if r.EstRawTokens > 0 {
			s.RawTokens += int64(r.EstRawTokens)
		}
		switch r.Mode {
		case "digest", "llm":
			s.DigestRuns++
			if r.Kind != "" {
				s.Kinds[r.Kind]++
			}
			if r.RawBytes > 0 {
				cut := 1 - float64(r.DigestBytes)/float64(r.RawBytes)
				if cut < 0 {
					cut = 0
				}
				if cut > 1 {
					cut = 1
				}
				ratios = append(ratios, cut)
			}
			if r.RawBytes > r.DigestBytes {
				s.SavedBytes += r.RawBytes - r.DigestBytes
			}
			if r.EstRawTokens > r.DigestTokens {
				s.SavedTokens += int64(r.EstRawTokens - r.DigestTokens)
				s.SavedTokenRuns++
			}
			if r.DigestTokens > 0 {
				toks = append(toks, r.DigestTokens)
			}
			s.DigestTokens += int64(r.DigestTokens)
		case "passthrough":
			s.PassThroughRuns++
			if r.Kind != "" {
				s.Kinds[r.Kind]++
			}
		case "raw":
			s.RawRuns++
		default:
			// Unknown/legacy modes without a mode value: treat as pass-through.
			s.PassThroughRuns++
		}
	}
	sort.Float64s(ratios)
	if n := len(ratios); n > 0 {
		if n%2 == 1 {
			s.MedianCut = ratios[n/2]
		} else {
			s.MedianCut = (ratios[n/2-1] + ratios[n/2]) / 2
		}
	}
	sort.Ints(toks)
	if n := len(toks); n > 0 {
		s.MedianDigestToken = toks[n/2]
		idx := int(math.Ceil(0.95*float64(n))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		s.P95DigestToken = toks[idx]
	}
	return s
}

func hb(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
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

func htok(n int64) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 1000000:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.1fk", float64(n)/1000), ".0k"), "k") + "k"
	default:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.1fM", float64(n)/1e6), ".0M"), "M") + "M"
	}
}

func comma(n int64) string {
	s := fmt.Sprintf("%d", n)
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

func pct(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }

func kindsLine(kinds map[string]int) string {
	type kv struct {
		k string
		v int
	}
	var arr []kv
	for k, v := range kinds {
		arr = append(arr, kv{k, v})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].v != arr[j].v {
			return arr[i].v > arr[j].v
		}
		return arr[i].k < arr[j].k
	})
	var parts []string
	for i, x := range arr {
		if i >= 8 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d", x.k, x.v))
	}
	return strings.Join(parts, ", ")
}

// RenderText returns the human-readable report.
func RenderText(s Summary, label string) string {
	var b strings.Builder
	title := "outgist stats"
	if label != "" {
		title += "  (" + label + ")"
	}
	fmt.Fprintf(&b, "%s\n", title)
	fmt.Fprintf(&b, "  runs           %d   digest %d · passthrough %d · raw %d", s.Runs, s.DigestRuns, s.PassThroughRuns, s.RawRuns)
	if s.ErrorRuns > 0 {
		fmt.Fprintf(&b, " · errors %d", s.ErrorRuns)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "  stored bytes   raw %s -> digest %s   saved %s (%.1f%%)\n",
		hb(s.RawBytes), hb(s.DigestBytes), hb(s.SavedBytes), ratioOf(s.SavedBytes, s.RawBytes)*100)
	fmt.Fprintf(&b, "  est. tokens    %s -> %s   saved ~%s (digest runs; heuristic +/-15%%)\n",
		htok(s.RawTokens), htok(s.DigestTokens), htok(s.SavedTokens))
	if s.DigestRuns > 0 {
		fmt.Fprintf(&b, "  median cut     %s   (digest runs)\n", pct(s.MedianCut))
		fmt.Fprintf(&b, "  digest tokens  p50 %s · p95 %s\n", comma(int64(s.MedianDigestToken)), comma(int64(s.P95DigestToken)))
	}
	if len(s.Kinds) > 0 {
		fmt.Fprintf(&b, "  kinds          %s\n", kindsLine(s.Kinds))
	}
	return b.String()
}

func ratioOf(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	r := float64(a) / float64(b)
	if r < 0 {
		return 0
	}
	if r > 1 {
		return 1
	}
	return r
}

// RenderMarkdown returns a markdown table for README / reports.
func RenderMarkdown(s Summary, label string) string {
	var b strings.Builder
	b.WriteString("| metric | value |\n|---|---|\n")
	fmt.Fprintf(&b, "| runs | %d (digest %d · passthrough %d · raw %d) |\n", s.Runs, s.DigestRuns, s.PassThroughRuns, s.RawRuns)
	fmt.Fprintf(&b, "| raw output bytes | %s |\n", hb(s.RawBytes))
	fmt.Fprintf(&b, "| digest bytes | %s |\n", hb(s.DigestBytes))
	fmt.Fprintf(&b, "| saved bytes (digest runs) | %s (%.1f%% of raw) |\n", hb(s.SavedBytes), ratioOf(s.SavedBytes, s.RawBytes)*100)
	fmt.Fprintf(&b, "| est. tokens | %s -> %s (saved ~%s) |\n", htok(s.RawTokens), htok(s.DigestTokens), htok(s.SavedTokens))
	if s.DigestRuns > 0 {
		fmt.Fprintf(&b, "| median byte cut (digest runs) | %s |\n", pct(s.MedianCut))
		fmt.Fprintf(&b, "| digest tokens p50 / p95 | %s / %s |\n", comma(int64(s.MedianDigestToken)), comma(int64(s.P95DigestToken)))
	}
	if len(s.Kinds) > 0 {
		fmt.Fprintf(&b, "| kinds | %s |\n", kindsLine(s.Kinds))
	}
	return b.String()
}
