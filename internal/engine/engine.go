// Package engine wires the pieces together for one captured run: spawn the
// child, ingest output to a spool, persist compressed blobs, run the reducer
// pipeline, render a digest and update the run record. Every failure inside
// outgist degrades to fallback output and never changes the child's exit code.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/outgist/outgist/internal/classify"
	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/digest"
	"github.com/outgist/outgist/internal/ingest"
	"github.com/outgist/outgist/internal/llm"
	"github.com/outgist/outgist/internal/reducer"
	"github.com/outgist/outgist/internal/runner"
	"github.com/outgist/outgist/internal/store"
	"github.com/outgist/outgist/internal/token"
)

// Options controls one engine run.
type Options struct {
	Args     []string
	Dir      string
	Env      []string
	Stdin    io.Reader
	Budget   int
	Label    string
	NoStore  bool
	Raw      bool // fully transparent: inherit stdio, no capture, no store
	ForceRaw bool // capture + store but return full raw output as the result
	Timeout  time.Duration
	UseLLM   bool
	Cfg      config.Config
	Store    *store.Store

	// Stdout/Stderr are used for --raw streaming and as the last-resort
	// fallback when the spool cannot be created.
	Stdout io.Writer
	Stderr io.Writer
	// RawStdin is the stdin wired to the child in --raw mode.
	RawStdin io.Reader
}

// Result is the outcome of a run.
type Result struct {
	RunID          string           `json:"id"`
	Mode           string           `json:"mode"` // passthrough | digest | llm | raw
	Kind           string           `json:"kind"`
	ExitCode       int              `json:"exit_code"`
	Digest         string           `json:"digest"`
	RawBytes       int64            `json:"bytes_in"`
	RawLines       int64            `json:"raw_lines"`
	DigestBytes    int              `json:"bytes_out"`
	EstRawTokens   int              `json:"tokens_in"`
	DigestTokens   int              `json:"tokens_out"`
	Truncated      bool             `json:"truncated"`
	DurationMs     int64            `json:"duration_ms"`
	WallMs         int64            `json:"wall_ms"`
	Stored         bool             `json:"stored"`
	OriginalStored bool             `json:"original_stored"`
	TimedOut       bool             `json:"timed_out,omitempty"`
	Binary         bool             `json:"binary,omitempty"`
	Realloc        bool             `json:"budget_realloc,omitempty"`
	OmittedLines   int              `json:"omitted_lines,omitempty"`
	Facts          digest.Facts     `json:"facts"`
	FactsMissing   []string         `json:"facts_missing,omitempty"`
	RedactHits     int              `json:"redact_hits,omitempty"`
	ReducerStats   map[string]int64 `json:"-"`
	FactsJSON      string           `json:"-"`
	StartErr       error            `json:"-"`
	Warnings       []string         `json:"warnings,omitempty"`
}

// ExitCodeForProcess maps a recorded exit code to a shell-compatible process
// exit code (negative signal codes become 128+signal).
func ExitCodeForProcess(code int) int {
	if code < 0 {
		return 128 + (-code)
	}
	return code
}

func clampBudget(b, fallback int) int {
	if b <= 0 {
		b = fallback
	}
	if b <= 0 {
		b = 1500
	}
	return config.ClampBudget(b)
}

// Run executes the requested command and returns the digest result. A non-nil
// Result is always returned; StartErr reports a failure to launch the child.
func Run(ctx context.Context, opt Options) *Result {
	startWall := time.Now()
	cfg := opt.Cfg
	if cfg.BudgetTokens == 0 {
		cfg = config.Default()
	}
	budget := clampBudget(opt.Budget, cfg.BudgetTokens)
	if cfg.IndexMaxLines <= 0 {
		cfg.IndexMaxLines = 200000
	}

	res := &Result{ExitCode: 127, Mode: "passthrough", Kind: "text"}
	warn := func(format string, a ...any) {
		res.Warnings = append(res.Warnings, fmt.Sprintf(format, a...))
	}

	// --raw: transparent stdio pass-through; no capture, no storage.
	if opt.Raw {
		r := runner.Run(ctx, runner.Spec{
			Args: opt.Args, Dir: opt.Dir, Env: opt.Env, Timeout: opt.Timeout,
			Inherit: true, Stdout: opt.Stdout, Stderr: opt.Stderr, RawStdin: opt.RawStdin,
		})
		res.Mode = "raw"
		res.ExitCode = r.ExitCode
		res.TimedOut = r.TimedOut
		res.DurationMs = r.Duration.Milliseconds()
		res.WallMs = time.Since(startWall).Milliseconds()
		res.StartErr = r.StartErr
		return res
	}
	if len(opt.Args) == 0 {
		res.StartErr = fmt.Errorf("empty command")
		return res
	}

	// Persistence setup: failures must never break the user command.
	persist := opt.Store != nil
	runID := ""
	if persist {
		id, err := opt.Store.NewRunID(ctx)
		if err != nil {
			warn("store: could not allocate run id: %v", err)
			persist = false
		} else {
			runID = id
		}
	}
	if runID == "" {
		runID = store.RandomRunID()
	}
	res.RunID = runID
	cmdline := strings.Join(opt.Args, " ")
	if persist {
		label := opt.Label
		if label == "" {
			label = store.LabelForCmd(opt.Args)
		}
		if err := opt.Store.CreateRun(ctx, store.Run{ID: runID, TS: time.Now().UnixMilli(), Cmd: cmdline, Cwd: opt.Dir, Label: label}); err != nil {
			warn("store: could not create run row: %v", err)
			persist = false
		}
	}

	sink, serr := ingest.NewSink()
	if serr != nil {
		// Cannot spool at all: transparent fallback so the command still runs.
		warn("ingest: spool unavailable (%v); running in raw pass-through mode", serr)
		r := runner.Run(ctx, runner.Spec{
			Args: opt.Args, Dir: opt.Dir, Env: opt.Env, Stdin: opt.Stdin, Timeout: opt.Timeout,
			Inherit: true, Stdout: opt.Stdout, Stderr: opt.Stderr, RawStdin: nil,
		})
		res.Mode = "raw"
		res.ExitCode = r.ExitCode
		res.TimedOut = r.TimedOut
		res.DurationMs = r.Duration.Milliseconds()
		res.WallMs = time.Since(startWall).Milliseconds()
		res.StartErr = r.StartErr
		return res
	}
	defer sink.Cleanup()

	r := runner.Run(ctx, runner.Spec{
		Args: opt.Args, Dir: opt.Dir, Env: opt.Env, Stdin: opt.Stdin, Timeout: opt.Timeout,
		Handler: sink.Add,
	})
	res.DurationMs = r.Duration.Milliseconds()
	res.TimedOut = r.TimedOut
	res.StartErr = r.StartErr
	if r.StartErr != nil {
		res.ExitCode = 127
		_, _ = sink.Close()
		if persist {
			_ = opt.Store.FinishRun(ctx, runID, store.RunUpdate{
				ExitCode: 127, DurationMs: res.DurationMs, Mode: "error", Kind: "error",
				ReducerStats: `{"start_error":1}`,
			})
		}
		return res
	}
	exit := r.ExitCode
	res.ExitCode = exit
	res.RawBytes = sink.RawBytes
	res.RawLines = sink.RawLines
	res.EstRawTokens = sink.EstRawTokens
	res.Binary = sink.Binary

	spoolPath, cerr := sink.Close()
	if cerr != nil {
		warn("ingest: spool write failed (%v); emitting fallback output", cerr)
	}

	// Writes the run's digest + final stats to the store.
	finish := func(mode, kind, body string, digestBytes, digestTokens int, stats map[string]int64) {
		if !persist {
			return
		}
		statsJSON, _ := json.Marshal(stats)
		if err := opt.Store.SaveDigest(ctx, runID, body, res.FactsJSON); err != nil {
			warn("store: could not save digest: %v", err)
		}
		upd := store.RunUpdate{
			ExitCode: exit, DurationMs: res.DurationMs, RawBytes: sink.RawBytes, RawLines: sink.RawLines,
			DigestBytes: int64(digestBytes), EstRawTokens: sink.EstRawTokens, DigestTokens: digestTokens,
			Mode: mode, Kind: kind, ReducerStats: string(statsJSON), Label: opt.Label,
		}
		if err := opt.Store.FinishRun(ctx, runID, upd); err != nil {
			warn("store: could not finish run row: %v", err)
			return
		}
		res.Stored = true
	}

	// Spool write failed: emit rings, keep the run record minimal.
	if cerr != nil {
		fb := sink.FallbackOutput()
		res.Mode = "passthrough"
		res.Kind = "text"
		res.Digest = string(fb)
		res.DigestBytes = len(fb)
		res.DigestTokens = token.EstimateBytes(fb)
		res.FactsJSON = "{}"
		finish("passthrough", "text", res.Digest, len(fb), res.DigestTokens, map[string]int64{"spool_failed": 1})
		res.WallMs = time.Since(startWall).Milliseconds()
		return res
	}

	// Binary output: pass raw bytes through untouched and store only a marker.
	if sink.Binary {
		data, rerr := ingest.ReadSpool(spoolPath)
		if rerr != nil {
			data = sink.FallbackOutput()
		}
		res.Mode = "raw"
		res.Kind = "binary"
		res.Digest = string(data)
		res.Binary = true
		res.DigestBytes = len(data)
		res.DigestTokens = token.EstimateBytes(data)
		res.FactsJSON = "{}"
		marker := fmt.Sprintf("[outgist] binary output (%d bytes) passed through untouched; original not stored\n", len(data))
		finish("raw", "binary", marker, len(data), res.DigestTokens, map[string]int64{"binary": 1})
		res.WallMs = time.Since(startWall).Milliseconds()
		return res
	}

	// Small output (below half the budget) or forced raw: pass the stored
	// stream through without a digest. A timed-out run always gets a digest so
	// the timeout and exit code 124 are visible.
	if !r.TimedOut && (opt.ForceRaw || res.EstRawTokens < budget/2) {
		data, rerr := ingest.ReadSpool(spoolPath)
		if rerr != nil {
			data = sink.FallbackOutput()
		}
		body := string(data)
		res.Digest = body
		res.DigestBytes = len(body)
		res.DigestTokens = token.EstimateBytes(data)
		res.Truncated = false
		kind := classify.Detect(body)
		res.Kind = kind
		if opt.ForceRaw {
			res.Mode = "raw"
		} else {
			res.Mode = "passthrough"
		}
		stats := map[string]int64{"passthrough": 1}
		// Store original unless --no-store.
		if persist && !opt.NoStore {
			if f, ferr := os.Open(spoolPath); ferr == nil {
				chunks, stored, werr := opt.Store.WriteBlobs(ctx, runID, f)
				f.Close()
				if werr != nil {
					warn("store: blob write failed: %v", werr)
				} else {
					res.OriginalStored = true
					stats["blob_chunks"] = int64(chunks)
					stats["blob_bytes"] = stored
				}
			}
		}
		digestBody := body
		if opt.ForceRaw && len(body) > 1<<20 {
			digestBody = fmt.Sprintf("[outgist] raw output (%d bytes) captured; original stored for recall\n", len(body))
			if opt.NoStore {
				digestBody = fmt.Sprintf("[outgist] raw output (%d bytes) captured; original not stored (--no-store)\n", len(body))
			}
		}
		res.FactsJSON = "{}"
		finish(res.Mode, kind, digestBody, len(body), res.DigestTokens, stats)
		res.Truncated = opt.ForceRaw // raw means full output was returned, not truncated
		if opt.ForceRaw {
			res.Truncated = false
		}
		res.WallMs = time.Since(startWall).Milliseconds()
		return res
	}

	// ---- digest mode ----
	sample := ingest.SampleSpool(spoolPath)
	kind := classify.Detect(sample)
	res.Kind = kind
	ws := findWorkspaceRoot(opt.Dir)

	// Persist compressed original (unless --no-store).
	if persist && !opt.NoStore {
		if f, ferr := os.Open(spoolPath); ferr == nil {
			chunks, stored, werr := opt.Store.WriteBlobs(ctx, runID, f)
			f.Close()
			if werr != nil {
				warn("store: blob write failed: %v", werr)
			} else {
				res.OriginalStored = true
				res.ReducerStats = map[string]int64{"blob_chunks": int64(chunks), "blob_bytes": stored}
			}
		}
	}

	// ---- pass 2: reducers + FTS indexing (bounded by pass2Timeout) ----
	canIndex := persist && !opt.NoStore && opt.Store.HasFTS() && cfg.IndexMaxLines > 0
	type pass2Outcome struct {
		findings   *reducer.Findings
		err        error
		idxCount   int
		idxWarning string
	}
	var cancelPass atomic.Bool
	outCh := make(chan pass2Outcome, 1)
	go func() {
		var out pass2Outcome
		defer func() {
			if rec := recover(); rec != nil {
				out = pass2Outcome{err: fmt.Errorf("panic in digest pipeline: %v", rec)}
			}
			outCh <- out
		}()
		pipeCfg := reducer.Config{Kind: kind, Cwd: opt.Dir, Workspace: ws, JSONMaxBytes: 4 << 20}
		var (
			idxBatch  []store.InfoLine
			idxCount  int
			idxBroken bool
			idxError  string
		)
		if canIndex {
			pipeCfg.OnInfo = func(lineNo int, text string) {
				if idxBroken || idxCount >= cfg.IndexMaxLines {
					return
				}
				idxBatch = append(idxBatch, store.InfoLine{LineNo: lineNo, Text: text})
				idxCount++
				if len(idxBatch) >= 400 {
					if err := opt.Store.InsertInfoLines(ctx, runID, idxBatch); err != nil {
						idxBroken = true
						idxError = err.Error()
					}
					idxBatch = idxBatch[:0]
				}
			}
		}
		p := reducer.New(pipeCfg)
		iterErr := ingest.EachLine(spoolPath, func(line string) error {
			if cancelPass.Load() {
				return errPassCanceled
			}
			p.Feed(line)
			return nil
		})
		if iterErr == nil && canIndex && !idxBroken && len(idxBatch) > 0 {
			if err := opt.Store.InsertInfoLines(ctx, runID, idxBatch); err != nil {
				idxBroken = true
				idxError = err.Error()
			}
		}
		out.idxCount = idxCount
		if idxBroken {
			out.idxWarning = idxError
		}
		if iterErr != nil {
			out.err = iterErr
			return
		}
		out.findings = p.Finish()
	}()

	timer := time.NewTimer(pass2Timeout())
	fallbackReason := ""
	var outcome pass2Outcome
	select {
	case outcome = <-outCh:
		timer.Stop()
	case <-timer.C:
		// Ask the pipeline to stop at the next line, wait for it to exit (so
		// the spool file is no longer in use), then fall back to the rings.
		cancelPass.Store(true)
		<-outCh
		fallbackReason = fmt.Sprintf("digest pipeline exceeded %s", pass2Timeout())
	}
	if fallbackReason == "" && outcome.idxWarning != "" {
		warn("store: FTS indexing stopped early: %s", outcome.idxWarning)
	}
	if fallbackReason == "" && outcome.err != nil {
		if errors.Is(outcome.err, errPassCanceled) {
			fallbackReason = "digest pipeline canceled"
		} else {
			fallbackReason = fmt.Sprintf("digest pipeline failed: %v", outcome.err)
		}
	}
	if fallbackReason != "" {
		// Fallback must never fail the user's command.
		warn("%s; emitting head+tail fallback output", fallbackReason)
		fb := sink.FallbackOutput()
		res.Mode = "passthrough"
		res.Kind = kind
		res.Digest = string(fb)
		res.DigestBytes = len(fb)
		res.DigestTokens = token.EstimateBytes(fb)
		res.Truncated = false
		res.FactsJSON = "{}"
		stats := map[string]int64{"fallback": 1}
		if strings.Contains(fallbackReason, "exceeded") {
			stats["fallback_timeout"] = 1
		} else {
			stats["fallback_error"] = 1
		}
		finish("passthrough", kind, res.Digest, len(fb), res.DigestTokens, stats)
		res.WallMs = time.Since(startWall).Milliseconds()
		return res
	}
	idxCount := outcome.idxCount
	findings := outcome.findings

	// ---- render digest ----
	note := ""
	if r.TimedOut {
		note = fmt.Sprintf("timed out after %s; the child process tree was killed", opt.Timeout)
	}
	din := digest.Input{
		RunID: runID, Cmd: cmdline, ExitCode: exit, DurationMs: res.DurationMs,
		RawBytes: sink.RawBytes, RawLines: int(sink.RawLines), EstRawTokens: sink.EstRawTokens,
		Findings: findings, Budget: budget, Note: note,
	}
	dout := digest.Render(din)
	body := dout.Body
	facts := dout.Facts
	digestBytes := dout.DigestBytes
	digestTokens := dout.DigestTokens
	factsMissing := dout.FactsMissing
	mode := "digest"
	redactHits := dout.RedactHits
	stats := map[string]int64{
		"r1_truncated_lines":        int64(findings.TruncatedLines),
		"r2_redactions":             int64(redactHits),
		"r3_stack_frames_omitted":   int64(findings.StackOmitted),
		"r3_stack_blocks":           int64(findings.StackBlocks),
		"r4_duplicate_lines_folded": int64(findings.DupFolded),
		"r6_json_lines":             0,
		"r7_diagnostics":            int64(findings.DiagTotal),
		"r8_diff_files":             0,
		"budget_items_hidden":       int64(dout.HiddenItems),
		"indexed_lines":             int64(idxCount),
		"blob_chunks":               res.ReducerStats["blob_chunks"],
		"blob_bytes":                res.ReducerStats["blob_bytes"],
	}
	if findings.Tests != nil {
		stats["r5_failures"] = int64(len(findings.Tests.Failures))
	}
	if findings.JSON != nil {
		stats["r6_json_lines"] = int64(len(findings.JSON.Lines))
	}
	if findings.Diffs != nil {
		stats["r8_diff_files"] = int64(findings.Diffs.TotalFiles)
	}
	if dout.BudgetRealloc {
		stats["budget_realloc"] = 1
	}

	// ---- optional LLM polish (BYOK, opt-in) ----
	if opt.UseLLM {
		if !cfg.LLM.Enabled {
			warn("llm: --llm requested but llm.enabled is false in config; keeping deterministic digest")
			stats["llm_fallback"] = 1
		} else {
			snippet := rawSnippet(spoolPath, 200, 6000)
			polished, ok, lerr := llm.Polish(ctx, cfg.LLM, body, snippet)
			if lerr != nil {
				warn("llm: %v; keeping deterministic digest", lerr)
				stats["llm_fallback"] = 1
			} else if !ok {
				warn("llm: empty response; keeping deterministic digest")
				stats["llm_fallback"] = 1
			} else if miss := digest.Verify(polished, facts); len(miss) > 0 {
				warn("llm: polished digest dropped because facts were missing (%s); keeping deterministic digest", strings.Join(miss, ", "))
				stats["llm_fallback"] = 1
			} else {
				body = polished
				mode = "llm"
				digestBytes = len(body)
				digestTokens = token.Estimate(body)
				factsMissing = nil
				stats["llm_used"] = 1
			}
		}
	}
	facts.RecallHintOK = strings.Contains(body, "outgist recall "+runID)
	facts.OmittedMarker = strings.Contains(body, "\nomitted  ")

	fjb, _ := json.Marshal(facts)
	res.FactsJSON = string(fjb)
	res.Facts = facts
	res.FactsMissing = factsMissing
	res.Mode = mode
	res.Digest = body
	res.DigestBytes = digestBytes
	res.DigestTokens = digestTokens
	res.Truncated = mode == "digest" || mode == "llm"
	res.OmittedLines = dout.OmittedLines
	res.RedactHits = redactHits
	res.Realloc = dout.BudgetRealloc
	res.ReducerStats = stats
	if findings.Tests != nil {
		stats["r5_failures"] = int64(len(findings.Tests.Failures))
	}

	finish(mode, kind, body, digestBytes, digestTokens, stats)
	res.WallMs = time.Since(startWall).Milliseconds()
	return res
}

var errPassCanceled = errors.New("digest pipeline canceled")

// pass2Timeout is the design's 3 second cap on the compression phase. The
// OUTGIST_COMPRESS_TIMEOUT_MS environment variable overrides it for experiments.
func pass2Timeout() time.Duration {
	if v := os.Getenv("OUTGIST_COMPRESS_TIMEOUT_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 50 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 3 * time.Second
}

// findWorkspaceRoot walks up from dir looking for a .git entry. It avoids
// spawning `git rev-parse` on every run (latency overhead budget is tight).
func findWorkspaceRoot(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	cur := abs
	for i := 0; i < 16; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return abs
}

// rawSnippet returns up to maxLines / maxBytes of the head of the spool for
// the optional LLM polish, sanitised and redacted.
func rawSnippet(spoolPath string, maxLines, maxBytes int) string {
	var b strings.Builder
	lines := 0
	_ = ingest.EachLine(spoolPath, func(line string) error {
		if lines >= maxLines || b.Len() >= maxBytes {
			return io.EOF
		}
		clean, _ := reducer.NormalizeLine(line)
		red, _ := reducer.Redact(clean)
		b.WriteString(red)
		b.WriteByte('\n')
		lines++
		return nil
	})
	s := b.String()
	if len(s) > maxBytes {
		s = s[:maxBytes]
	}
	return s
}
