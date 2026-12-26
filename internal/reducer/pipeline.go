package reducer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/outgist/outgist/internal/encoding"
)

// Config configures a Pipeline run.
type Config struct {
	// Kind is the classifier result (pytest, jest, gotest, cargo, stack, diff,
	// json, log, text). Reducers are mostly kind-agnostic; kind only helps the
	// test parser pick a framework name for synthetic summaries.
	Kind string
	// Cwd is the working directory of the command (used for workspace frames).
	Cwd string
	// Workspace is the git root or cwd; stack frames inside it are always kept.
	Workspace string
	// JSONMaxBytes caps how much of a JSON document is buffered for shaping.
	JSONMaxBytes int
	// OnInfo, when set, receives every "information line" in order. It is used
	// to stream lines into the FTS5 index without buffering them in memory.
	OnInfo func(lineNo int, text string)
}

// TailLine is a numbered line kept for tail/notes rendering.
type TailLine struct {
	No   int
	Text string
}

// DupLine is one folded duplicate group.
type DupLine struct {
	Text      string
	Count     int
	FirstLine int
	Category  int // 0 other, 1 warning, 2 error
}

// Findings is the complete deterministic result of the reducer pipeline.
type Findings struct {
	Kind           string
	TotalLines     int
	NonEmptyLines  int
	TruncatedLines int

	FirstError     string
	FirstErrorLine int
	LastError      string
	LastErrorLine  int
	Warnings       int

	SummaryLine  string
	SummaryLines []string

	Tests        *TestSection
	Diags        []DiagGroup
	DiagTotal    int
	Stacks       []StackBlock
	StackBlocks  int
	StackOmitted int
	Diffs        *DiffSection
	JSON         *JSONSection
	JSONInvalid  bool
	Dupes        []DupLine
	DupFolded    int

	KeyLines []TailLine
	Tail     []TailLine

	Cwd       string
	Workspace string
}

// Pipeline is a single-pass, bounded-memory streaming reducer. Feed is called
// once per normalised line, in order; Finish returns the immutable findings.
type Pipeline struct {
	cfg Config
	No  int

	prevClean  string
	prevLineNo int

	f        Findings
	sawFirst bool

	// JSON accumulation
	jsonMode  bool
	jsonBuf   strings.Builder
	jsonSize  int
	jsonTotal int
	jsonOver  bool

	// helpers
	dedupe    map[string]*dupEntry
	stackSeen map[string]int
	t         testsState
	d         diagState
	x         diffState
	stack     *stackState

	summaryList []string
	summarySeen map[string]bool
	keySeen     map[string]bool
}

var (
	strongErrRe = regexp.MustCompile(`(?i)(^E\s{2,}\S)|((?:^|[\s(\["'])(?:[A-Za-z_][\w.$]*)?(?:Error|Exception|Throwable)\b\s*[:)：])|((?:^|\s)(?:panic|fatal)(?::|\s))|^FAILED\b|^FAIL\b|^\s*FAIL\s+\S|^--- FAIL:|^\s*✕|^\s*●\s|error\[[A-Z]?\d+\]:|error TS\d+:|:\s*(?:fatal )?error:|^Traceback \(most recent call last\)|^goroutine \d+ \[|^thread '.+' panicked at|^Uncaught\b|^UnhandledPromiseRejection|(?:错误|异常|失败)\s*[:：]|错误\s|出错`)
	keyLineRe   = regexp.MustCompile(`(?i)\b(error|failed|failure|fatal|panic|exception|timeout|timed out|denied|refused|killed|oomkilled|crashloopbackoff|unhealthy|backoff|warning)\b|错误\s|异常[:：]|失败[:：]|超时|出错`)
	reWarnLine  = regexp.MustCompile(`(?i)\b(warn|warning)\b|deprecat`)

	genericSummaryRe = regexp.MustCompile(`(?i)(^Found \d+ errors?.*$)|(^\d+ errors?(?:, \d+ warnings?)?$)|(^BUILD (SUCCESSFUL|FAILED).*$)|(^Successfully (built|installed|packaged).*$)|(^\d+ warnings?(?:, \d+ errors?)?$)`)
)

// New creates a pipeline for one run.
func New(cfg Config) *Pipeline {
	if cfg.JSONMaxBytes <= 0 {
		cfg.JSONMaxBytes = jsonMaxBytes
	}
	return &Pipeline{
		cfg: cfg,
		t:   newTestsState(),
		f: Findings{
			Kind:      cfg.Kind,
			Cwd:       cfg.Cwd,
			Workspace: cfg.Workspace,
		},
		summarySeen: make(map[string]bool),
		keySeen:     make(map[string]bool),
	}
}

// Feed consumes one raw spool line (without its trailing newline).
func (p *Pipeline) Feed(raw string) {
	p.No++
	clean, trunc := encoding.Normalize(raw)
	if trunc {
		p.f.TruncatedLines++
	}

	if strings.TrimSpace(clean) == "" {
		if p.x.active {
			// A blank line ends a diff once hunks are done.
			p.x.active = false
			p.x.inHunks = false
		}
		if p.stack != nil {
			_, ended := p.stack.feed("", p.No)
			if ended {
				p.finishStack()
			}
		}
		p.prevClean, p.prevLineNo = clean, p.No
		return
	}
	p.f.NonEmptyLines++

	low := strings.ToLower(clean)

	// Index information lines (FTS5). This runs before any reducer consumes the
	// line so the index reflects what was in the output.
	if p.cfg.OnInfo != nil && isInfoLineLow(clean, low) {
		p.cfg.OnInfo(p.No, clean)
	}

	if !p.sawFirst {
		p.sawFirst = true
		tr := strings.TrimSpace(clean)
		if strings.HasPrefix(tr, "{") || strings.HasPrefix(tr, "[") {
			p.jsonMode = true
		}
	}

	if p.jsonMode {
		p.jsonTotal += len(clean) + 1
		if !p.jsonOver {
			if p.jsonSize+len(clean)+1 > p.cfg.JSONMaxBytes {
				p.jsonOver = true
			} else {
				p.jsonBuf.WriteString(clean)
				p.jsonBuf.WriteByte('\n')
				p.jsonSize += len(clean) + 1
			}
		}
		p.noteError(clean, low, p.No)
		if genericSummaryCandidate(low) && genericSummaryRe.MatchString(strings.TrimSpace(clean)) {
			p.addSummaryLine(strings.TrimSpace(clean))
		}
		p.appendTail(clean, p.No)
		p.prevClean, p.prevLineNo = clean, p.No
		return
	}

	// Diff handling comes before generic processing: changed lines can contain
	// anything, including words like "error".
	if p.diffFeed(clean, p.No) {
		p.prevClean, p.prevLineNo = clean, p.No
		return
	}

	// Continue an open stack block.
	if p.stack != nil {
		consumed, ended := p.stack.feed(clean, p.No)
		if ended {
			p.finishStack()
		}
		if consumed {
			p.prevClean, p.prevLineNo = clean, p.No
			return
		}
	}

	// A new stack block can start at this line, unless we are inside a test
	// failure block: there, indented "at ..." lines are frames captured by R5.
	if p.stack == nil && p.t.py == nil && p.t.jest == nil {
		if st := p.maybeStartStack(clean); st != nil {
			p.stack = st
			p.prevClean, p.prevLineNo = clean, p.No
			return
		}
	}

	// Generic summary lines.
	if genericSummaryCandidate(low) && genericSummaryRe.MatchString(strings.TrimSpace(clean)) {
		p.addSummaryLine(strings.TrimSpace(clean))
	}

	p.noteError(clean, low, p.No)
	if strings.Contains(low, "warn") || strings.Contains(low, "deprecat") {
		if reWarnLine.MatchString(clean) {
			p.f.Warnings++
		}
	}

	// Tests first: failure lines and summaries must not be folded by dedupe.
	consumedTests := p.t.feed(p, clean, low, p.No)
	consumedDiag := false
	if !consumedTests {
		consumedDiag = p.diagFeed(clean, low, p.No)
	}
	if !consumedTests && !consumedDiag {
		p.dedupeFeed(clean, low, p.No)
	}

	p.appendTail(clean, p.No)
	p.prevClean, p.prevLineNo = clean, p.No
}

func (p *Pipeline) addSummaryLine(s string) {
	if s == "" || len(p.summaryList) >= 6 || p.summarySeen[s] {
		return
	}
	p.summarySeen[s] = true
	p.summaryList = append(p.summaryList, s)
}

func (p *Pipeline) isSummaryLine(clean string) bool {
	return genericSummaryRe.MatchString(strings.TrimSpace(clean))
}

// noteHints cheaply pre-filter lines before running the (expensive) error and
// key-line regexes. All hints are lowercase.
var noteHints = []string{
	"error", "fail", "fatal", "panic", "exception", "timeout", "timed out", "denied", "refused",
	"killed", "oomkilled", "crashloop", "unhealthy", "backoff", "warning", "traceback", "goroutine",
	"uncaught", "unhandled", "panicked", "错误", "异常", "失败", "超时", "出错",
}

var keyHints = append(append([]string{}, noteHints...), "warn", "deprecat")

func genericSummaryCandidate(low string) bool {
	return strings.Contains(low, "error") || strings.Contains(low, "warning") ||
		strings.Contains(low, "build") || strings.Contains(low, "success") || strings.Contains(low, "found")
}

func (p *Pipeline) noteError(clean, low string, no int) {
	t := strings.TrimSpace(clean)
	if t == "" {
		return
	}
	if strings.HasPrefix(t, "● Console") {
		return
	}
	candidate := false
	if (clean[0] == 'E' || clean[0] == 'e') && len(clean) > 3 && (clean[1] == ' ' || clean[1] == '\t') && strings.TrimSpace(clean[2:]) != "" {
		candidate = true // pytest "E   AssertionError: ..." style
	}
	if !candidate {
		candidate = containsAny(low, noteHints) || strings.ContainsAny(clean, "✕●")
	}
	if candidate && strongErrRe.MatchString(clean) {
		line := truncateRunes(t, 300)
		if p.f.FirstError == "" {
			p.f.FirstError = line
			p.f.FirstErrorLine = no
		}
		p.f.LastError = line
		p.f.LastErrorLine = no
		p.addKeyLine(t, no)
		return
	}
	if containsAny(low, keyHints) {
		p.addKeyLine(t, no)
	}
}

func (p *Pipeline) addKeyLine(t string, no int) {
	if len(p.f.KeyLines) >= 12 {
		return
	}
	line := truncateRunes(t, 300)
	key := DedupeKey(line)
	if key == "" || p.keySeen[key] {
		return
	}
	p.keySeen[key] = true
	p.f.KeyLines = append(p.f.KeyLines, TailLine{No: no, Text: line})
}

func (p *Pipeline) appendTail(clean string, no int) {
	t := truncateRunes(strings.TrimSpace(clean), 300)
	if t == "" {
		return
	}
	p.f.Tail = append(p.f.Tail, TailLine{No: no, Text: t})
	if len(p.f.Tail) > 8 {
		p.f.Tail = p.f.Tail[len(p.f.Tail)-8:]
	}
}

// Finish closes all open structures and returns the findings. Finish is
// idempotent in the sense that it closes whatever is open; call it once.
func (p *Pipeline) Finish() *Findings {
	if p.stack != nil {
		p.finishStack()
	}
	if p.jsonMode {
		p.finishJSON()
	}
	if p.x.totalFiles > 0 {
		p.finishDiff()
	}
	if ts := p.t.finish(p); ts != nil {
		p.f.Tests = ts
	}
	p.finishDiags()
	p.finishDedupe()

	p.f.TotalLines = p.No
	p.f.SummaryLines = append([]string(nil), p.summaryList...)
	switch {
	case p.f.Tests != nil && p.f.Tests.SummaryLine != "":
		p.f.SummaryLine = p.f.Tests.SummaryLine
	case len(p.summaryList) > 0:
		p.f.SummaryLine = p.summaryList[len(p.summaryList)-1]
	}
	return &p.f
}

func (p *Pipeline) finishJSON() {
	if p.jsonOver {
		p.f.JSON = &JSONSection{Overflow: true, TopKeys: jsonOverflowTopKeys(p.jsonBuf.String())}
		return
	}
	raw := strings.TrimSpace(p.jsonBuf.String())
	if raw == "" {
		p.f.JSONInvalid = true
		return
	}
	lines, ok := summarizeJSON([]byte(raw), jsonMaxShapeLines)
	if !ok {
		p.f.JSONInvalid = true
		return
	}
	p.f.JSON = &JSONSection{Lines: lines}
}

// SummaryFromFindings is exposed for tests that need the resolved summary.
func SummaryFromFindings(f *Findings) string {
	if f == nil {
		return ""
	}
	if f.SummaryLine != "" {
		return f.SummaryLine
	}
	return fmt.Sprint("")
}
