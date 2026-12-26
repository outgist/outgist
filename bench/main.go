// Command bench runs the outgist benchmark corpus end to end: it generates
// deterministic fixtures, drives the real outgist binary (run + recall), checks
// must-keep facts against regexes, evaluates recall hit@1 / hit@3, and prints
// or writes a summary. See bench/README section in docs/BENCHMARK.md.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RunOutput mirrors the subset of `outgist run --json` the harness needs.
type RunOutput struct {
	ID         string `json:"id"`
	ExitCode   int    `json:"exit_code"`
	Mode       string `json:"mode"`
	Kind       string `json:"kind"`
	Digest     string `json:"digest"`
	BytesIn    int64  `json:"bytes_in"`
	BytesOut   int    `json:"bytes_out"`
	TokensIn   int    `json:"tokens_in"`
	TokensOut  int    `json:"tokens_out"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"duration_ms"`
	WallMs     int64  `json:"wall_ms"`
	RawLines   int64  `json:"raw_lines"`
	Stored     bool   `json:"stored"`
}

// RecallOutput mirrors `outgist recall --json`.
type RecallOutput struct {
	ID      string `json:"id"`
	Mode    string `json:"mode"`
	Matches []struct {
		Line int    `json:"line"`
		Text string `json:"text"`
	} `json:"matches"`
	Truncated     bool `json:"truncated"`
	NextAfterLine int  `json:"next_after_line"`
}

// CaseResult is the per-case measurement written to the results JSON.
type CaseResult struct {
	ID             string   `json:"id"`
	Category       string   `json:"category"`
	Kind           string   `json:"kind"`
	Mode           string   `json:"mode"`
	Encoding       string   `json:"encoding,omitempty"`
	RawBytes       int      `json:"raw_bytes"`
	DigestBytes    int      `json:"digest_bytes"`
	Cut            float64  `json:"cut"`
	TokensIn       int      `json:"tokens_in"`
	TokensOut      int      `json:"tokens_out"`
	FactsTotal     int      `json:"facts_total"`
	FactsHit       int      `json:"facts_hit"`
	FactsMissed    []string `json:"facts_missed,omitempty"`
	QuestionsTotal int      `json:"questions_total"`
	Hit1           int      `json:"hit_1"`
	Hit3           int      `json:"hit_3"`
	RecallMisses   []string `json:"recall_misses,omitempty"`
	LatencyMs      float64  `json:"latency_ms"`
	ChildMs        int64    `json:"child_ms"`
	OverheadMs     float64  `json:"overhead_ms"`
	ExitOK         bool     `json:"exit_ok"`
	Error          string   `json:"error,omitempty"`
}

// CategorySummary aggregates one corpus category.
type CategorySummary struct {
	Category        string  `json:"category"`
	Cases           int     `json:"cases"`
	MedianCutPct    float64 `json:"median_cut_pct"`
	FactCoveragePct float64 `json:"fact_coverage_pct"`
	Hit1Pct         float64 `json:"hit1_pct"`
	Hit3Pct         float64 `json:"hit3_pct"`
	P50Tokens       int     `json:"p50_tokens"`
	P95Tokens       int     `json:"p95_tokens"`
	P50LatencyMs    float64 `json:"p50_latency_ms"`
	P95LatencyMs    float64 `json:"p95_latency_ms"`
}

// Summary is the aggregate report and the baseline file format.
type Summary struct {
	Cases            int               `json:"cases"`
	Budget           int               `json:"budget"`
	GeneratedAt      string            `json:"generated_at"`
	TotalRawBytes    int64             `json:"total_raw_bytes"`
	TotalDigestBytes int64             `json:"total_digest_bytes"`
	MedianCutPct     float64           `json:"median_cut_pct"`
	MeanCutPct       float64           `json:"mean_cut_pct"`
	MinCutPct        float64           `json:"min_cut_pct"`
	MaxCutPct        float64           `json:"max_cut_pct"`
	P50DigestTokens  int               `json:"p50_digest_tokens"`
	P95DigestTokens  int               `json:"p95_digest_tokens"`
	MaxDigestTokens  int               `json:"max_digest_tokens"`
	P50InputTokens   int               `json:"p50_input_tokens"`
	FactsTotal       int               `json:"facts_total"`
	FactsHit         int               `json:"facts_hit"`
	FactCoveragePct  float64           `json:"fact_coverage_pct"`
	QuestionsTotal   int               `json:"questions_total"`
	Hit1             int               `json:"hit1"`
	Hit3             int               `json:"hit3"`
	Hit1Pct          float64           `json:"hit1_pct"`
	Hit3Pct          float64           `json:"hit3_pct"`
	ExitOK           int               `json:"exit_ok"`
	ExitOKPct        float64           `json:"exit_ok_pct"`
	NonDigestModes   int               `json:"non_digest_modes"`
	P50LatencyMs     float64           `json:"p50_latency_ms"`
	P95LatencyMs     float64           `json:"p95_latency_ms"`
	P50OverheadMs    float64           `json:"p50_overhead_ms"`
	P95OverheadMs    float64           `json:"p95_overhead_ms"`
	OverheadPctP95   float64           `json:"overhead_pct_p95"`
	Errors           int               `json:"errors"`
	Categories       []CategorySummary `json:"categories"`
}

type resultsFile struct {
	Summary Summary      `json:"summary"`
	Results []CaseResult `json:"results"`
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "bench: "+format+"\n", a...)
	os.Exit(2)
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("go.mod not found in current directory or any parent")
}

func buildBinary(root, workDir string) (string, error) {
	name := "outgist"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(workDir, name)
	cmd := exec.Command("go", "build", "-o", out, "./cmd/outgist")
	cmd.Dir = root
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out, nil
}

// selectCases picks n cases evenly spread across the corpus so small smoke runs
// still cover every category.
func selectCases(all []Case, n int) []Case {
	if n <= 0 || n >= len(all) {
		return all
	}
	step := float64(len(all)) / float64(n)
	out := make([]Case, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, all[int(float64(i)*step)])
	}
	return out
}

func pct(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func sortedCopy(vals []float64) []float64 {
	out := append([]float64(nil), vals...)
	sort.Float64s(out)
	return out
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func runCase(bin, root, fixtureDir string, env []string, budget int, c Case, idx int) CaseResult {
	res := CaseResult{ID: c.ID, Category: c.Category, Kind: c.Kind, RawBytes: len(c.Data), Encoding: c.Encoding}
	fixture := filepath.Join(fixtureDir, fmt.Sprintf("%03d-%s.out", idx, c.ID))
	if err := os.WriteFile(fixture, c.Data, 0o600); err != nil {
		res.Error = "write fixture: " + err.Error()
		return res
	}
	defer os.Remove(fixture)

	args := []string{"run", "--budget", strconv.Itoa(budget), "--json", "--", bin, "__replay", "--exit", strconv.Itoa(c.ExitCode), fixture}
	start := time.Now()
	stdout, stderr, err := runCmd(root, env, 180*time.Second, bin, args...)
	latMs := float64(time.Since(start).Microseconds()) / 1000.0
	res.LatencyMs = round2(latMs)
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			res.Error = "exec: " + err.Error()
			return res
		}
		// Non-zero exit is expected for failing fixtures; JSON is still on stdout.
	}
	var ro RunOutput
	if jerr := json.Unmarshal(stdout, &ro); jerr != nil {
		res.Error = fmt.Sprintf("bad json (exec err=%v, stderr=%s)", err, truncateStr(string(stderr), 200))
		return res
	}
	rawBytes := len(c.Data)
	if ro.BytesIn > 0 {
		rawBytes = int(ro.BytesIn)
	}
	res.Mode = ro.Mode
	res.Kind = ro.Kind
	res.RawBytes = rawBytes
	res.DigestBytes = ro.BytesOut
	if rawBytes > 0 {
		res.Cut = 1 - float64(ro.BytesOut)/float64(rawBytes)
	}
	res.TokensIn = ro.TokensIn
	res.TokensOut = ro.TokensOut
	res.ChildMs = ro.DurationMs
	res.ExitOK = ro.ExitCode == c.ExitCode
	// Processing overhead inside outgist: wall time measured by outgist itself minus the
	// child's runtime. This excludes OS process creation of the outgist binary,
	// which is captured separately by LatencyMs.
	if ro.WallMs > 0 && ro.WallMs >= ro.DurationMs {
		res.OverheadMs = float64(ro.WallMs - ro.DurationMs)
	} else if over := res.LatencyMs - float64(ro.DurationMs); over > 0 {
		res.OverheadMs = round2(over)
	}

	// Facts: each regex must match the digest text.
	res.FactsTotal = len(c.RequiredFacts)
	for _, pat := range c.RequiredFacts {
		re, cerr := regexp.Compile(pat)
		if cerr != nil {
			res.FactsMissed = append(res.FactsMissed, "BAD_REGEX:"+pat)
			continue
		}
		if re.MatchString(ro.Digest) {
			res.FactsHit++
		} else {
			res.FactsMissed = append(res.FactsMissed, pat)
		}
	}

	// Combined output of the child does not matter beyond exit code; run errors
	// on malformed exit are tolerated when JSON parsed.
	_ = stderr

	// Recall questions.
	res.QuestionsTotal = len(c.Questions)
	for _, q := range c.Questions {
		rargs := []string{"recall", ro.ID, "--grep", q.Grep, "--json", "--max-bytes", "8192"}
		rout, rerrBuf, rerr := runCmd(root, env, 60*time.Second, bin, rargs...)
		if rerr != nil && len(rout) == 0 {
			res.RecallMisses = append(res.RecallMisses, fmt.Sprintf("grep %q: exec failed: %v (%s)", q.Grep, rerr, truncateStr(string(rerrBuf), 120)))
			continue
		}
		var rec RecallOutput
		if jerr := json.Unmarshal(rout, &rec); jerr != nil {
			res.RecallMisses = append(res.RecallMisses, fmt.Sprintf("grep %q: bad json: %v", q.Grep, jerr))
			continue
		}
		expected := make(map[int]bool, len(q.ExpectedLines))
		for _, ln := range q.ExpectedLines {
			expected[ln] = true
		}
		hit1, hit3 := false, false
		for i, m := range rec.Matches {
			if expected[m.Line] {
				if i == 0 {
					hit1 = true
				}
				if i < 3 {
					hit3 = true
				}
			}
		}
		if hit1 {
			res.Hit1++
		}
		if hit3 {
			res.Hit3++
		} else {
			var got []int
			for i, m := range rec.Matches {
				if i >= 3 {
					break
				}
				got = append(got, m.Line)
			}
			res.RecallMisses = append(res.RecallMisses, fmt.Sprintf("grep %q: got lines %v, expected one of %v (mode=%s, total=%d)", q.Grep, got, q.ExpectedLines, rec.Mode, len(rec.Matches)))
		}
	}
	return res
}

func runCmd(dir string, env []string, timeout time.Duration, name string, args ...string) (stdout, stderr []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("timeout after %s", timeout)
	}
	return out.Bytes(), errb.Bytes(), err
}

func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func summarize(results []CaseResult, budget int) Summary {
	s := Summary{Cases: len(results), Budget: budget, GeneratedAt: time.Now().Format(time.RFC3339)}
	var cuts, toks, ins, lat, over, overPct []float64
	for _, r := range results {
		if r.Error != "" {
			s.Errors++
			continue
		}
		s.TotalRawBytes += int64(r.RawBytes)
		s.TotalDigestBytes += int64(r.DigestBytes)
		cuts = append(cuts, r.Cut*100)
		toks = append(toks, float64(r.TokensOut))
		ins = append(ins, float64(r.TokensIn))
		lat = append(lat, r.LatencyMs)
		over = append(over, r.OverheadMs)
		if r.ChildMs > 0 {
			overPct = append(overPct, r.OverheadMs/float64(r.ChildMs)*100)
		}
		s.FactsTotal += r.FactsTotal
		s.FactsHit += r.FactsHit
		s.QuestionsTotal += r.QuestionsTotal
		s.Hit1 += r.Hit1
		s.Hit3 += r.Hit3
		if r.ExitOK {
			s.ExitOK++
		}
		if r.Mode != "digest" {
			s.NonDigestModes++
		}
	}
	n := len(results) - s.Errors
	if len(cuts) > 0 {
		sc := sortedCopy(cuts)
		s.MedianCutPct = round1(pct(sc, 0.5))
		var sum float64
		for _, v := range cuts {
			sum += v
		}
		s.MeanCutPct = round1(sum / float64(len(cuts)))
		s.MinCutPct = round1(sc[0])
		s.MaxCutPct = round1(sc[len(sc)-1])
	}
	if len(toks) > 0 {
		st := sortedCopy(toks)
		s.P50DigestTokens = int(math.Round(pct(st, 0.5)))
		s.P95DigestTokens = int(math.Round(pct(st, 0.95)))
		s.MaxDigestTokens = int(st[len(st)-1])
		si := sortedCopy(ins)
		s.P50InputTokens = int(math.Round(pct(si, 0.5)))
	}
	if s.FactsTotal > 0 {
		s.FactCoveragePct = round2(float64(s.FactsHit) / float64(s.FactsTotal) * 100)
	}
	if s.QuestionsTotal > 0 {
		s.Hit1Pct = round2(float64(s.Hit1) / float64(s.QuestionsTotal) * 100)
		s.Hit3Pct = round2(float64(s.Hit3) / float64(s.QuestionsTotal) * 100)
	}
	if n > 0 {
		s.ExitOKPct = round2(float64(s.ExitOK) / float64(n) * 100)
	}
	if len(lat) > 0 {
		sl := sortedCopy(lat)
		s.P50LatencyMs = round1(pct(sl, 0.5))
		s.P95LatencyMs = round1(pct(sl, 0.95))
		so := sortedCopy(over)
		s.P50OverheadMs = round1(pct(so, 0.5))
		s.P95OverheadMs = round1(pct(so, 0.95))
	}
	if len(overPct) > 0 {
		s.OverheadPctP95 = round1(pct(sortedCopy(overPct), 0.95))
	}
	// Per-category breakdown, preserving corpus order.
	order := []string{}
	groups := map[string][]CaseResult{}
	for _, r := range results {
		if _, ok := groups[r.Category]; !ok {
			order = append(order, r.Category)
		}
		groups[r.Category] = append(groups[r.Category], r)
	}
	for _, cat := range order {
		rs := groups[cat]
		cs := CategorySummary{Category: cat, Cases: len(rs)}
		var cc, tt, ll []float64
		fh, ft, h1, h3, noErr, qTot := 0, 0, 0, 0, 0, 0
		for _, r := range rs {
			if r.Error != "" {
				continue
			}
			noErr++
			cc = append(cc, r.Cut*100)
			tt = append(tt, float64(r.TokensOut))
			ll = append(ll, r.LatencyMs)
			fh += r.FactsHit
			ft += r.FactsTotal
			h1 += r.Hit1
			h3 += r.Hit3
			qTot += r.QuestionsTotal
		}
		if len(cc) > 0 {
			cs.MedianCutPct = round1(pct(sortedCopy(cc), 0.5))
			st := sortedCopy(tt)
			cs.P50Tokens = int(math.Round(pct(st, 0.5)))
			cs.P95Tokens = int(math.Round(pct(st, 0.95)))
			sl := sortedCopy(ll)
			cs.P50LatencyMs = round1(pct(sl, 0.5))
			cs.P95LatencyMs = round1(pct(sl, 0.95))
		}
		if ft > 0 {
			cs.FactCoveragePct = round2(float64(fh) / float64(ft) * 100)
		}
		if qTot > 0 {
			cs.Hit1Pct = round2(float64(h1) / float64(qTot) * 100)
			cs.Hit3Pct = round2(float64(h3) / float64(qTot) * 100)
		}
		s.Categories = append(s.Categories, cs)
	}
	return s
}

func fmtPct(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func fmtInt(n int) string {
	s := strconv.Itoa(n)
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

func fmtBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f := float64(n)
	for _, u := range []string{"KB", "MB", "GB"} {
		f /= 1024
		if f < 1024 {
			return fmt.Sprintf("%.1f %s", f, u)
		}
	}
	return fmt.Sprintf("%.1f TB", f/1024)
}

func renderMarkdown(s Summary, results []CaseResult) string {
	var b strings.Builder
	b.WriteString("# outgist benchmark report\n\n")
	fmt.Fprintf(&b, "Generated: %s · cases: %d · digest budget: %d tokens · platform: %s/%s · Go: %s\n\n",
		s.GeneratedAt, s.Cases, s.Budget, runtime.GOOS, runtime.GOARCH, runtime.Version())

	b.WriteString("## Overall\n\n| metric | value |\n|---|---|\n")
	fmt.Fprintf(&b, "| cases | %d |\n", s.Cases)
	fmt.Fprintf(&b, "| total raw bytes | %s |\n", fmtBytes(s.TotalRawBytes))
	fmt.Fprintf(&b, "| total digest bytes | %s |\n", fmtBytes(s.TotalDigestBytes))
	fmt.Fprintf(&b, "| median byte cut | %s |\n", fmtPct(s.MedianCutPct))
	fmt.Fprintf(&b, "| mean byte cut | %s (range %s – %s) |\n", fmtPct(s.MeanCutPct), fmtPct(s.MinCutPct), fmtPct(s.MaxCutPct))
	fmt.Fprintf(&b, "| digest tokens p50 / p95 / max | %s / %s / %s |\n", fmtInt(s.P50DigestTokens), fmtInt(s.P95DigestTokens), fmtInt(s.MaxDigestTokens))
	fmt.Fprintf(&b, "| input tokens p50 | %s |\n", fmtInt(s.P50InputTokens))
	fmt.Fprintf(&b, "| contract facts coverage | %s (%d / %d) |\n", fmtPct(s.FactCoveragePct), s.FactsHit, s.FactsTotal)
	fmt.Fprintf(&b, "| recall hit@1 / hit@3 | %s / %s (%d / %d) |\n", fmtPct(s.Hit1Pct), fmtPct(s.Hit3Pct), s.Hit3, s.QuestionsTotal)
	fmt.Fprintf(&b, "| exit code fidelity | %s (%d / %d) |\n", fmtPct(s.ExitOKPct), s.ExitOK, s.Cases-s.Errors)
	fmt.Fprintf(&b, "| end-to-end latency p50 / p95 | %.1f ms / %.1f ms |\n", s.P50LatencyMs, s.P95LatencyMs)
	fmt.Fprintf(&b, "| outgist overhead p50 / p95 | %.1f ms / %.1f ms (p95 %.1f%% of child time) |\n", s.P50OverheadMs, s.P95OverheadMs, s.OverheadPctP95)
	fmt.Fprintf(&b, "| non-digest modes | %d |\n", s.NonDigestModes)
	fmt.Fprintf(&b, "| errors | %d |\n\n", s.Errors)

	b.WriteString("## By category\n\n")
	b.WriteString("| category | cases | median cut | facts | hit@1 | hit@3 | tokens p50 | tokens p95 | latency p50 | latency p95 |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, c := range s.Categories {
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s | %.1f ms | %.1f ms |\n",
			c.Category, c.Cases, fmtPct(c.MedianCutPct), fmtPct(c.FactCoveragePct), fmtPct(c.Hit1Pct), fmtPct(c.Hit3Pct),
			fmtInt(c.P50Tokens), fmtInt(c.P95Tokens), c.P50LatencyMs, c.P95LatencyMs)
	}
	b.WriteString("\n## Method\n\n")
	b.WriteString("- Every case is generated deterministically by `bench/corpus.go` (synthetic but shaped after real pytest, jest, go test, cargo, rustc, Python/Java/Node stacks, git diffs, JSON API responses, kubectl describe and Chinese/GBK logs).\n")
	b.WriteString("- Each case is executed end to end: `outgist run --budget N --json -- outgist __replay --exit <code> <fixture>`; the digest is then checked against per-case required-fact regexes, and every recall question is answered through `outgist recall <id> --grep ... --json`.\n")
	b.WriteString("- `cut = 1 - digest_bytes / raw_bytes` where raw bytes are the child's original output bytes (GBK bytes for GBK cases) and digest bytes are UTF-8.\n")
	b.WriteString("- `hit@1` requires the expected line to be the first returned match; `hit@3` allows it to be among the first three matches.\n")
	b.WriteString("- `overhead = wall_ms (measured inside outgist around the run) - child duration`; it covers ingest, zstd compression, SQLite writes, reducer pipeline, digest rendering and FTS indexing. `end-to-end latency` additionally includes OS process creation of the outgist binary and is dominated by process startup when the wrapped command is short.\n")
	b.WriteString("- Token counts use the built-in heuristic (`±15%`). Memory (RSS) is not measured by this harness.\n")

	// Misses section.
	type miss struct {
		kind, text string
	}
	var misses []miss
	for _, r := range results {
		for _, m := range r.FactsMissed {
			misses = append(misses, miss{"fact", fmt.Sprintf("%s: %s", r.ID, truncateStr(m, 140))})
		}
		for _, m := range r.RecallMisses {
			misses = append(misses, miss{"recall", fmt.Sprintf("%s: %s", r.ID, truncateStr(m, 160))})
		}
	}
	if len(misses) > 0 {
		b.WriteString("\n## Misses\n\n")
		if len(misses) > 40 {
			misses = misses[:40]
		}
		for _, m := range misses {
			fmt.Fprintf(&b, "- [%s] %s\n", m.kind, m.text)
		}
	}
	return b.String()
}

func checkBaseline(cur, base Summary) []string {
	var issues []string
	if cur.Errors > 0 {
		issues = append(issues, fmt.Sprintf("benchmark errors: %d", cur.Errors))
	}
	if cur.Cases != base.Cases {
		issues = append(issues, fmt.Sprintf("case count changed: %d vs baseline %d", cur.Cases, base.Cases))
	}
	if cur.MedianCutPct < base.MedianCutPct-2.0 {
		issues = append(issues, fmt.Sprintf("median cut dropped %.1fpp (%.1f%% -> %.1f%%)", base.MedianCutPct-cur.MedianCutPct, base.MedianCutPct, cur.MedianCutPct))
	}
	if cur.FactCoveragePct < base.FactCoveragePct-2.0 {
		issues = append(issues, fmt.Sprintf("fact coverage dropped %.2fpp (%.2f%% -> %.2f%%)", base.FactCoveragePct-cur.FactCoveragePct, base.FactCoveragePct, cur.FactCoveragePct))
	}
	if cur.Hit3Pct < base.Hit3Pct-2.0 {
		issues = append(issues, fmt.Sprintf("recall hit@3 dropped %.2fpp (%.2f%% -> %.2f%%)", base.Hit3Pct-cur.Hit3Pct, base.Hit3Pct, cur.Hit3Pct))
	}
	return issues
}

func main() {
	binFlag := flag.String("bin", "", "path to the outgist binary (built automatically when empty)")
	nCases := flag.Int("cases", 0, "number of cases to run (0 = all 300; small values pick evenly across categories)")
	budget := flag.Int("budget", 1500, "digest token budget passed to outgist run")
	jsonOut := flag.String("json", "", "write full results JSON to this path")
	mdOut := flag.String("md", "", "write the markdown report to this path")
	writeCases := flag.String("write-cases", "", "write case metadata JSONL to this path")
	baselineOut := flag.String("baseline", "", "write the summary baseline JSON to this path")
	checkPath := flag.String("check", "", "compare this run against a baseline JSON and exit 1 on regression")
	keep := flag.Bool("keep", false, "keep the temporary fixtures and OUTGIST_HOME directory")
	verbose := flag.Bool("v", false, "print one line per case")
	flag.Parse()

	root, err := moduleRoot()
	if err != nil {
		fatal("%v", err)
	}
	all := GenerateAll()
	if len(all) != 300 {
		fatal("corpus has %d cases, expected 300", len(all))
	}

	if *writeCases != "" {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		for _, c := range all {
			if err := enc.Encode(c.CaseMeta); err != nil {
				fatal("encode case meta: %v", err)
			}
		}
		if err := os.WriteFile(*writeCases, buf.Bytes(), 0o644); err != nil {
			fatal("write cases: %v", err)
		}
		fmt.Printf("wrote %d case annotations to %s\n", len(all), *writeCases)
		if flag.NArg() == 0 && *jsonOut == "" && *mdOut == "" && *baselineOut == "" && *checkPath == "" && !*verbose {
			return
		}
	}

	selected := selectCases(all, *nCases)
	var base Summary
	haveBase := false
	if *checkPath != "" {
		raw, rerr := os.ReadFile(*checkPath)
		if rerr != nil {
			fatal("read baseline: %v", rerr)
		}
		if jerr := json.Unmarshal(raw, &base); jerr != nil {
			fatal("parse baseline: %v", jerr)
		}
		haveBase = true
		if *nCases == 0 && base.Cases > 0 && base.Cases < len(all) {
			selected = selectCases(all, base.Cases)
		}
	}

	workDir, err := os.MkdirTemp("", "outgist-bench-*")
	if err != nil {
		fatal("temp dir: %v", err)
	}
	if !*keep {
		defer os.RemoveAll(workDir)
	} else {
		fmt.Printf("keeping work dir: %s\n", workDir)
	}
	fixtureDir := filepath.Join(workDir, "fixtures")
	home := filepath.Join(workDir, "home")
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		fatal("mkdir fixtures: %v", err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		fatal("mkdir home: %v", err)
	}
	env := append(os.Environ(), "OUTGIST_HOME="+home)

	bin := *binFlag
	if bin == "" {
		bin, err = buildBinary(root, workDir)
		if err != nil {
			fatal("build outgist: %v", err)
		}
	}
	if abs, aerr := filepath.Abs(bin); aerr == nil {
		bin = abs
	}

	// Warm up the database and OS caches once (not measured).
	_, _, _ = runCmd(root, env, 30*time.Second, bin, "run", "--", bin, "__replay", "--exit", "0", filepath.Join(fixtureDir, "warmup.out"))

	fmt.Printf("outgist bench: %d cases, budget %d tokens, bin %s\n", len(selected), *budget, bin)
	startAll := time.Now()
	results := make([]CaseResult, 0, len(selected))
	for i, c := range selected {
		res := runCase(bin, root, fixtureDir, env, *budget, c, i)
		results = append(results, res)
		if *verbose {
			fmt.Printf("  [%3d/%d] %-22s mode=%-9s cut=%5.1f%% tok=%4d facts=%d/%d recall=%d/%d lat=%.0fms %s\n",
				i+1, len(selected), res.ID, res.Mode, res.Cut*100, res.TokensOut, res.FactsHit, res.FactsTotal, res.Hit3, res.QuestionsTotal, res.LatencyMs, res.Error)
		} else if (i+1)%25 == 0 || i+1 == len(selected) {
			fmt.Printf("  ... %d/%d\n", i+1, len(selected))
		}
	}
	sum := summarize(results, *budget)
	fmt.Printf("done in %s\n", time.Since(startAll).Round(time.Millisecond))
	printSummary(sum)

	if *mdOut != "" {
		if err := os.WriteFile(*mdOut, []byte(renderMarkdown(sum, results)), 0o644); err != nil {
			fatal("write markdown: %v", err)
		}
		fmt.Printf("markdown report: %s\n", *mdOut)
	}
	if *jsonOut != "" {
		blob, _ := json.MarshalIndent(resultsFile{Summary: sum, Results: results}, "", "  ")
		blob = append(blob, '\n')
		if err := os.WriteFile(*jsonOut, blob, 0o644); err != nil {
			fatal("write results: %v", err)
		}
		fmt.Printf("results json: %s\n", *jsonOut)
	}
	if *baselineOut != "" {
		blob, _ := json.MarshalIndent(sum, "", "  ")
		blob = append(blob, '\n')
		if err := os.WriteFile(*baselineOut, blob, 0o644); err != nil {
			fatal("write baseline: %v", err)
		}
		fmt.Printf("baseline: %s\n", *baselineOut)
	}
	if haveBase {
		issues := checkBaseline(sum, base)
		if len(issues) > 0 {
			fmt.Fprintln(os.Stderr, "baseline check FAILED:")
			for _, is := range issues {
				fmt.Fprintln(os.Stderr, "  - "+is)
			}
			os.Exit(1)
		}
		fmt.Printf("baseline check PASSED (cut %.1f%% vs %.1f%%, facts %.2f%% vs %.2f%%, hit@3 %.2f%% vs %.2f%%)\n",
			sum.MedianCutPct, base.MedianCutPct, sum.FactCoveragePct, base.FactCoveragePct, sum.Hit3Pct, base.Hit3Pct)
	}
}

func printSummary(s Summary) {
	fmt.Printf("cases=%d  median cut=%.1f%%  mean cut=%.1f%%  facts=%.2f%% (%d/%d)  hit@1=%.2f%%  hit@3=%.2f%%  exit=%.1f%%  errors=%d\n",
		s.Cases, s.MedianCutPct, s.MeanCutPct, s.FactCoveragePct, s.FactsHit, s.FactsTotal, s.Hit1Pct, s.Hit3Pct, s.ExitOKPct, s.Errors)
	fmt.Printf("tokens p50/p95/max=%d/%d/%d  latency p50/p95=%.1f/%.1f ms  overhead p50/p95=%.1f/%.1f ms\n",
		s.P50DigestTokens, s.P95DigestTokens, s.MaxDigestTokens, s.P50LatencyMs, s.P95LatencyMs, s.P50OverheadMs, s.P95OverheadMs)
	for _, c := range s.Categories {
		fmt.Printf("  %-9s n=%-3d cut=%5.1f%% facts=%6.2f%% hit@1=%6.2f%% hit@3=%6.2f%% tok p50/p95=%4d/%4d lat p95=%.0fms\n",
			c.Category, c.Cases, c.MedianCutPct, c.FactCoveragePct, c.Hit1Pct, c.Hit3Pct, c.P50Tokens, c.P95Tokens, c.P95LatencyMs)
	}
}
