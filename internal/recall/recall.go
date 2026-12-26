// Package recall fetches original output snippets for a stored run. The fast
// path uses the FTS5 index of information lines; if that returns no verified
// hit it falls back to a single streaming scan over the zstd blobs, so recall
// stays correct for arbitrary text with O(1) memory.
package recall

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/outgist/outgist/internal/encoding"
	"github.com/outgist/outgist/internal/store"
)

// Options parameterises a recall request.
type Options struct {
	ID        string
	Grep      string
	Regex     bool
	StartLine int // 1-based inclusive; 0 = unset
	EndLine   int // 1-based inclusive; 0 = unset
	Context   int
	AfterLine int // only return lines/matches strictly after this line
	MaxBytes  int // output text budget; 0 = default 8192
}

// Match is a numbered line returned by recall.
type Match struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Result is the outcome of a recall call. Text is the complete, ready-to-print
// response (header + numbered lines + pagination footer).
type Result struct {
	ID            string  `json:"id"`
	Mode          string  `json:"mode"` // digest | lines | grep | unavailable
	Text          string  `json:"text"`
	Matches       []Match `json:"matches,omitempty"`
	Lines         int     `json:"lines"`
	TotalMatches  int     `json:"total_matches,omitempty"`
	Truncated     bool    `json:"truncated"`
	NextAfterLine int     `json:"next_after_line,omitempty"`
	Unavailable   bool    `json:"-"`
	Note          string  `json:"note,omitempty"`
}

const (
	defaultMaxBytes = 8192
	maxContext      = 20
	maxLineRunes    = 8000
)

var maxLineMarker = " …[line clipped]"

// Recall executes a recall request against a stored run.
func Recall(ctx context.Context, st *store.Store, opt Options) (*Result, error) {
	if opt.MaxBytes == 0 {
		opt.MaxBytes = defaultMaxBytes
	}
	if opt.MaxBytes < 0 {
		opt.MaxBytes = defaultMaxBytes
	}
	if opt.Context < 0 {
		opt.Context = 0
	}
	if opt.Context > maxContext {
		opt.Context = maxContext
	}

	if _, err := st.GetRun(ctx, opt.ID); err != nil {
		return nil, err
	}

	// Summary view: no grep and no line range.
	if strings.TrimSpace(opt.Grep) == "" && opt.StartLine <= 0 && opt.EndLine <= 0 {
		body, _, derr := st.GetDigest(ctx, opt.ID)
		if derr != nil {
			if errors.Is(derr, store.ErrNotFound) {
				return nil, store.ErrNotFound
			}
			return nil, derr
		}
		return &Result{ID: opt.ID, Mode: "digest", Text: body, Lines: countLines(body)}, nil
	}

	has, err := st.HasBlobs(ctx, opt.ID)
	if err != nil {
		return nil, err
	}
	if !has {
		body, _, _ := st.GetDigest(ctx, opt.ID)
		note := fmt.Sprintf("[outgist recall] original output for run %s was not stored (--no-store or binary output); showing digest only\n", opt.ID)
		if body != "" {
			note += "\n" + body
		}
		return &Result{ID: opt.ID, Mode: "unavailable", Text: note, Unavailable: true, Note: "original output not stored"}, nil
	}

	if opt.StartLine > 0 || opt.EndLine > 0 {
		return linesRecall(ctx, st, opt)
	}
	return grepRecall(ctx, st, opt)
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

type gLine struct {
	No   int
	Text string
}

func sanLine(raw string) string {
	raw = strings.TrimSuffix(raw, "\n")
	raw = strings.TrimSuffix(raw, "\r")
	s := encoding.Sanitize(raw)
	if len(s) > maxLineRunes*4 {
		s = clipRunes(s, maxLineRunes) + maxLineMarker
	}
	return s
}

func clipRunes(s string, max int) string {
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}

func clipBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const marker = "…[clipped]"
	room := max - len(marker)
	if room < 0 {
		room = 0
	}
	cut := 0
	for i := range s {
		if i > room {
			break
		}
		cut = i
	}
	return s[:cut] + marker
}

func rangeStr(a, b int) string {
	if a == b {
		return fmt.Sprintf("%d", a)
	}
	return fmt.Sprintf("%d-%d", a, b)
}

// linesRecall implements "outgist recall <id> --lines A-B".
func linesRecall(ctx context.Context, st *store.Store, opt Options) (*Result, error) {
	start := opt.StartLine
	if start <= 0 {
		start = 1
	}
	end := opt.EndLine
	if end <= 0 {
		end = start + 199
	}
	if opt.AfterLine > 0 && opt.AfterLine+1 > start {
		start = opt.AfterLine + 1
	}
	if end < start {
		return nil, fmt.Errorf("empty line range: start %d is after end %d", start, end)
	}

	rc, err := st.BlobReader(ctx, opt.ID)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	br := bufio.NewReaderSize(rc, 256*1024)
	var collected []gLine
	no := 0
	// Stop reading as soon as we pass `end`; memory is bounded by the range
	// which is in turn bounded by MaxBytes during assembly.
	for {
		raw, rerr := br.ReadString('\n')
		if len(raw) > 0 {
			no++
			if no >= start && no <= end {
				collected = append(collected, gLine{No: no, Text: sanLine(raw)})
			}
			if no >= end {
				break
			}
		}
		if rerr != nil {
			break
		}
	}

	if len(collected) == 0 {
		text := fmt.Sprintf("[outgist recall @ lines 0]  no lines in requested range (run has %d lines or range starts past end) · run %s\n", no, opt.ID)
		return &Result{ID: opt.ID, Mode: "lines", Text: text, Note: "no lines in range"}, nil
	}

	actualEnd := collected[len(collected)-1].No
	id := opt.ID
	footer := func(lastNo int) string {
		return fmt.Sprintf("... [truncated at %d bytes; continue: outgist recall %s --lines %d-%d]", opt.MaxBytes, id, lastNo+1, actualEnd)
	}
	lines, ranges, lastNo, truncated := assemble([][]gLine{collected}, opt.MaxBytes, footer)
	header := fmt.Sprintf("[outgist recall @ lines %s]  run %s", strings.Join(ranges, ", "), id)
	text := header + "\n" + strings.Join(lines, "\n") + "\n"

	matches := make([]Match, 0, len(collected))
	for _, gl := range collected {
		if gl.No <= lastNo {
			matches = append(matches, Match{Line: gl.No, Text: gl.Text})
		}
	}
	res := &Result{ID: id, Mode: "lines", Text: text, Matches: matches, Lines: len(matches), Truncated: truncated}
	if truncated {
		res.NextAfterLine = lastNo
	}
	return res, nil
}

// assemble renders numbered lines within maxBytes. It skips overlapping lines
// from neighbouring blocks, computes the displayed ranges and appends the
// pagination footer when truncated.
func assemble(blocks [][]gLine, maxBytes int, footer func(lastNo int) string) (lines []string, ranges []string, lastNo int, truncated bool) {
	used := 0
	for _, blk := range blocks {
		bFirst, bLast := 0, 0
		for _, ln := range blk {
			if ln.No <= lastNo {
				continue
			}
			s := fmt.Sprintf("%d | %s", ln.No, ln.Text)
			cost := len(s) + 1
			if used+cost > maxBytes {
				if len(lines) == 0 {
					room := maxBytes - 1
					if room < 16 {
						room = 16
					}
					s = clipBytes(s, room)
					lines = append(lines, s)
					used += len(s) + 1
					lastNo = ln.No
					bFirst, bLast = ln.No, ln.No
				}
				if bFirst > 0 {
					ranges = append(ranges, rangeStr(bFirst, bLast))
				}
				truncated = true
				if footer != nil && lastNo > 0 {
					lines = append(lines, footer(lastNo))
				}
				return
			}
			lines = append(lines, s)
			used += cost
			lastNo = ln.No
			if bFirst == 0 {
				bFirst = ln.No
			}
			bLast = ln.No
		}
		if bFirst > 0 {
			ranges = append(ranges, rangeStr(bFirst, bLast))
		}
	}
	return
}

// scanGrep performs one streaming pass. match reports whether a line matches
// (already accounting for afterLine). scanCapBytes stops the scan once enough
// material has been collected that the output is guaranteed to be truncated.
func scanGrep(r io.Reader, match func(no int, text string) bool, context, afterLine, scanCapBytes int) (blocks [][]gLine, matches []Match, totalLines int) {
	br := bufio.NewReaderSize(r, 256*1024)
	var ring []gLine
	var open []gLine
	openEnd := 0
	isOpen := false
	scanned := 0

	closeOpen := func() {
		if isOpen {
			blocks = append(blocks, open)
			open = nil
			isOpen = false
		}
	}

	no := 0
	for {
		raw, rerr := br.ReadString('\n')
		if len(raw) > 0 {
			no++
			text := sanLine(raw)
			hit := no > afterLine && match(no, text)

			if isOpen && no > openEnd {
				closeOpen()
			}
			if !isOpen {
				if hit {
					open = make([]gLine, 0, context*2+2)
					for _, rl := range ring {
						if rl.No > afterLine {
							open = append(open, rl)
							scanned += len(rl.Text) + 12
						}
					}
					open = append(open, gLine{No: no, Text: text})
					scanned += len(text) + 12
					openEnd = no + context
					isOpen = true
					matches = append(matches, Match{Line: no, Text: text})
				}
			} else {
				open = append(open, gLine{No: no, Text: text})
				scanned += len(text) + 12
				if hit {
					openEnd = no + context
					matches = append(matches, Match{Line: no, Text: text})
				}
			}
			if context > 0 {
				ring = append(ring, gLine{No: no, Text: text})
				if len(ring) > context {
					ring = ring[len(ring)-context:]
				}
			}
			if scanCapBytes > 0 && scanned > scanCapBytes {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	closeOpen()
	return blocks, matches, no
}

// verifyCandidates reads the candidate line numbers produced by FTS5 and keeps
// only those whose raw text really contains the (case-insensitive) substring.
func verifyCandidates(ctx context.Context, st *store.Store, id string, cands []int, lowerTerm string) ([]int, bool) {
	set := make(map[int]bool, len(cands))
	for _, n := range cands {
		set[n] = true
	}
	last := 0
	for _, n := range cands {
		if n > last {
			last = n
		}
	}
	rc, err := st.BlobReader(ctx, id)
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	br := bufio.NewReaderSize(rc, 256*1024)
	var out []int
	no := 0
	for {
		raw, rerr := br.ReadString('\n')
		if len(raw) > 0 {
			no++
			if set[no] {
				text := strings.ToLower(sanLine(raw))
				if strings.Contains(text, lowerTerm) {
					out = append(out, no)
				}
			}
			if no >= last {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	return out, true
}

func grepRecall(ctx context.Context, st *store.Store, opt Options) (*Result, error) {
	term := opt.Grep
	lower := strings.ToLower(term)
	var re *regexp.Regexp
	if opt.Regex {
		var err error
		re, err = regexp.Compile(term)
		if err != nil {
			return nil, fmt.Errorf("invalid --regex %q: %w", term, err)
		}
	}
	matchFn := func(no int, text string) bool {
		if opt.Regex {
			return re.MatchString(text)
		}
		return strings.Contains(strings.ToLower(text), lower)
	}

	scanCap := opt.MaxBytes*2 + 16384
	var (
		blocks  [][]gLine
		matches []Match
		total   int
		ok      bool
	)

	// Path A: FTS5 candidates -> verify against the raw lines.
	if !opt.Regex && st.HasFTS() && strings.TrimSpace(term) != "" {
		if cands, ferr := st.SearchFTS(ctx, opt.ID, term, 1000); ferr == nil && len(cands) > 0 {
			if verified, vok := verifyCandidates(ctx, st, opt.ID, cands, lower); vok && len(verified) > 0 {
				known := make(map[int]bool, len(verified))
				for _, n := range verified {
					known[n] = true
				}
				if rc, rerr := st.BlobReader(ctx, opt.ID); rerr == nil {
					blocks, matches, total = scanGrep(rc, func(no int, _ string) bool { return known[no] }, opt.Context, opt.AfterLine, scanCap)
					rc.Close()
					ok = true
				}
			}
		}
	}

	// Path B: full streaming scan.
	if !ok {
		rc, rerr := st.BlobReader(ctx, opt.ID)
		if rerr != nil {
			return nil, rerr
		}
		blocks, matches, total = scanGrep(rc, matchFn, opt.Context, opt.AfterLine, scanCap)
		rc.Close()
	}

	if len(matches) == 0 {
		text := fmt.Sprintf("[outgist recall @ 0 matches]  grep %q · run %s (searched %d lines)\n", term, opt.ID, total)
		return &Result{ID: opt.ID, Mode: "grep", Text: text, Note: "no matches"}, nil
	}

	id := opt.ID
	contextFlag := ""
	if opt.Context > 0 {
		contextFlag = fmt.Sprintf(" -C %d", opt.Context)
	}
	footer := func(lastNo int) string {
		return fmt.Sprintf("... [truncated at %d bytes; continue: outgist recall %s --grep %q%s --after-line %d]", opt.MaxBytes, id, term, contextFlag, lastNo)
	}
	lines, ranges, lastNo, truncated := assemble(blocks, opt.MaxBytes, footer)
	header := fmt.Sprintf("[outgist recall @ lines %s]  grep %q · %d matches · run %s", strings.Join(ranges, ", "), term, len(matches), id)
	text := header + "\n" + strings.Join(lines, "\n") + "\n"

	emitted := make(map[int]bool, len(matches))
	for _, s := range lines {
		if i := strings.Index(s, " | "); i > 0 {
			n := 0
			for _, c := range s[:i] {
				if c < '0' || c > '9' {
					n = -1
					break
				}
				n = n*10 + int(c-'0')
			}
			if n > 0 {
				emitted[n] = true
			}
		}
	}
	var inc []Match
	for _, m := range matches {
		if emitted[m.Line] {
			inc = append(inc, m)
		}
	}

	res := &Result{ID: id, Mode: "grep", Text: text, Matches: inc, Lines: len(inc), TotalMatches: len(matches), Truncated: truncated}
	if truncated {
		res.NextAfterLine = lastNo
	}
	return res, nil
}
