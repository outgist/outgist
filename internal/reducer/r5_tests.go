package reducer

import (
	"fmt"
	"regexp"
	"strings"
)

// R5 — test / build summary. Parses pytest, jest, go test and cargo test
// output: summary line, failure list (file:line · test · message) and counts.

// Failure is one failed test / diagnostic item.
type Failure struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Test    string `json:"test"`
	Message string `json:"message,omitempty"`
	SrcLine int    `json:"src_line,omitempty"`
}

// TestSection is the structured result of R5.
type TestSection struct {
	Framework    string
	SummaryLine  string
	SummaryExtra []string
	Failures     []Failure
	TotalFailed  int
	TotalPassed  int
	TotalSkipped int
	Dropped      int
}

const (
	maxFailures = 200
	maxMsgRunes = 200
)

type pyBlock struct {
	name       string
	headerLine int
	file       string
	line       int
	lineMsg    string
	eMsg       string
}

type jestBlock struct {
	name       string
	headerLine int
	file       string
	line       int
	msg        string
	expected   string
	received   string
	suite      bool
	ignore     bool
}

type testsState struct {
	inferFramework string

	summaryLine       string
	summaryExtra      []string
	summaryCandidates []string

	failures []Failure
	dropped  int

	py   *pyBlock
	jest *jestBlock

	// gotest
	sawGo    bool
	goCur    int
	goFile   string
	goLine   int
	goMsg    string
	okPkgs   int
	failPkgs int

	// cargo
	cargoCur     int
	cargoWaitMsg bool

	// counters parsed from the most recent summary line
	failed, passed, skipped, ignored, errors, total int
}

func newTestsState() testsState {
	return testsState{goCur: -1, cargoCur: -1}
}

var (
	rePySectionStart = regexp.MustCompile(`^_{3,}\s+(.+?)\s+_{3,}\s*$`)
	rePySummaryEq    = regexp.MustCompile(`^=+\s*(.+?)\s*=+\s*$`)
	rePySummaryPlain = regexp.MustCompile(`^(\d+ (?:failed|passed|errors?|skipped|deselected|xfailed|xpassed)\b.*?\bin [\d.]+s(?:\s*\(.*\))?)$`)
	rePySummaryText  = regexp.MustCompile(`\b\d+ (?:passed|failed|errors?|skipped|deselected|xfailed|xpassed|warnings?|no tests ran)\b`)
	rePyShort        = regexp.MustCompile(`^(FAILED|ERROR)\s+(\S+?)(?:\s+-\s+(.*))?$`)
	rePyFileLine     = regexp.MustCompile(`^(\S+?\.py):(\d+):\s*(.*)$`)
	rePyE            = regexp.MustCompile(`^E\s+(.*)$`)

	reJestBlockStart = regexp.MustCompile(`^\s*●\s+(.+?)\s*$`)
	reJestFailLine   = regexp.MustCompile(`^\s*[✕×✗]\s+(.+?)\s*$`)
	reJestDotTime    = regexp.MustCompile(`\s+\(\d+\s*m?s\)$`)
	reJestFrame      = regexp.MustCompile(`^\s*at\s+(?:async\s+)?(?:(.*?)\s+\()?([^()\s]+):(\d+):(\d+)\)?\s*$`)
	reJestExpected   = regexp.MustCompile(`^\s*Expected:\s*(.*)$`)
	reJestReceived   = regexp.MustCompile(`^\s*Received:\s*(.*)$`)
	reJestErrLine    = regexp.MustCompile(`^\s*([A-Za-z_$][\w.$]*(?:Error|Exception)):\s*(.*)$`)
	reJestTests      = regexp.MustCompile(`^Tests:\s+(.+)$`)
	reJestSuites     = regexp.MustCompile(`^Test Suites:\s+(.+)$`)
	reJestBlockTerm  = regexp.MustCompile(`^(?:PASS|FAIL)\s+\S+$`)

	reGoRun     = regexp.MustCompile(`^=== RUN\s+(\S+)`)
	reGoFail    = regexp.MustCompile(`^--- FAIL:\s+(\S+)`)
	reGoPass    = regexp.MustCompile(`^--- (?:PASS|SKIP):\s+(\S+)`)
	reGoLogLine = regexp.MustCompile(`^\s+(\S+?_test\.go):(\d+):\s*(.*)$`)
	reGoOKPkg   = regexp.MustCompile(`^ok\s+(\S+)(?:\s+\(cached\))?(?:\s+[\d.]+s)?$`)
	reGoFailPkg = regexp.MustCompile(`^FAIL\s+(\S+)(?:\s+[\d.]+s)?$`)

	reCargoTestLine = regexp.MustCompile(`^test\s+(\S+)\s+\.\.\.\s+(ok|FAILED|ignored)(?:\s|$)`)
	reCargoStdout   = regexp.MustCompile(`^----\s+(.+?)\s+stdout\s+----$`)
	reCargoResult   = regexp.MustCompile(`^test result:\s+(.+)$`)
	reCargoPanicOld = regexp.MustCompile(`panicked at '([^']*)',\s+(.+?):(\d+):(\d+)`)
	reCargoPanicNew = regexp.MustCompile(`panicked at\s+(.+?):(\d+):(\d+):?`)

	reCount = regexp.MustCompile(`(?i)(\d+)\s+(failed|passed|skipped|ignored|errors?|warnings?|total|deselected|xfailed|xpassed)\b`)
)

func pyShortName(target string) string {
	target = strings.TrimSpace(target)
	if i := strings.LastIndex(target, "::"); i >= 0 {
		return target[i+2:]
	}
	return target
}

func jestShortName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "● ")
	if i := strings.LastIndex(name, " › "); i >= 0 {
		return strings.TrimSpace(name[i+len(" › "):])
	}
	return name
}

func stripJestTime(s string) string {
	return strings.TrimSpace(reJestDotTime.ReplaceAllString(s, ""))
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, `\`, "/")
	return p
}

func sameFile(a, b string) bool {
	a, b = normalizePath(a), normalizePath(b)
	if a == b {
		return true
	}
	if strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a) {
		return true
	}
	return false
}

func cleanMsg(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	return truncateRunes(s, maxMsgRunes)
}

func (ts *testsState) infer(name string) {
	if ts.inferFramework == "" {
		ts.inferFramework = name
	}
}

// upsert inserts or merges a failure. Merging allows a detail block (which has
// file:line) and a short summary line (which has the message) to combine even
// when they are far apart in the output.
func (ts *testsState) upsert(test, file string, line int, msg string, src int) int {
	test = strings.TrimSpace(test)
	if test == "" {
		test = "(unnamed)"
	}
	file = normalizePath(file)
	msg = cleanMsg(msg)
	for i := range ts.failures {
		f := &ts.failures[i]
		if f.Test != test {
			continue
		}
		if file != "" && f.File != "" && !sameFile(f.File, file) {
			continue
		}
		if f.File == "" && file != "" {
			f.File = file
		}
		if f.Line == 0 && line > 0 {
			f.Line = line
		}
		if msg != "" && (f.Message == "" || len(msg) > len(f.Message)) {
			f.Message = msg
		}
		if f.SrcLine == 0 && src > 0 {
			f.SrcLine = src
		}
		return i
	}
	if len(ts.failures) >= maxFailures {
		ts.dropped++
		return -1
	}
	ts.failures = append(ts.failures, Failure{File: file, Line: line, Test: test, Message: msg, SrcLine: src})
	return len(ts.failures) - 1
}

func (ts *testsState) resetCounts() {
	ts.failed, ts.passed, ts.skipped, ts.ignored, ts.errors, ts.total = 0, 0, 0, 0, 0, 0
}

func (ts *testsState) parseCounts(s string) {
	for _, m := range reCount.FindAllStringSubmatch(s, -1) {
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		switch strings.ToLower(m[2]) {
		case "failed":
			ts.failed = n
		case "passed":
			ts.passed = n
		case "skipped":
			ts.skipped = n
		case "ignored":
			ts.ignored = n
		case "error", "errors":
			ts.errors = n
		case "total":
			ts.total = n
		}
	}
}

func isPytestSummaryText(inner string) bool {
	return rePySummaryText.MatchString(inner)
}

func (ts *testsState) setPytestSummary(inner string) {
	ts.infer("pytest")
	ts.summaryLine = strings.TrimSpace(inner)
	ts.resetCounts()
	ts.parseCounts(ts.summaryLine)
}

func (ts *testsState) pyConsume(line string, no int) bool {
	t := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(t, "===="), strings.HasPrefix(t, "----"), strings.HasPrefix(t, "____"),
		strings.HasPrefix(t, "FAILED "), strings.HasPrefix(t, "ERROR "), strings.HasPrefix(t, "=== "):
		return false
	}
	if m := rePyFileLine.FindStringSubmatch(line); m != nil {
		if ts.py.file == "" {
			ts.py.file = m[1]
			ts.py.line, _ = atoiSafe(m[2])
			ts.py.lineMsg = m[3]
		}
		return true
	}
	if m := rePyE.FindStringSubmatch(t); m != nil {
		if ts.py.eMsg == "" {
			ts.py.eMsg = strings.TrimSpace(m[1])
		}
		return true
	}
	return true
}

func (ts *testsState) finishPyBlock() {
	pb := ts.py
	ts.py = nil
	if pb == nil {
		return
	}
	name := strings.TrimSpace(pb.name)
	if name == "" {
		return
	}
	msg := pb.eMsg
	if msg == "" {
		msg = pb.lineMsg
	}
	if pb.file == "" && pb.line == 0 && msg == "" {
		return
	}
	ts.upsert(pyShortName(name), pb.file, pb.line, msg, pb.headerLine)
}

func (ts *testsState) jestConsume(line string, no int) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return true
	}
	if strings.HasPrefix(t, "✕") || strings.HasPrefix(t, "×") || strings.HasPrefix(t, "✗") ||
		strings.HasPrefix(t, "✓") || strings.HasPrefix(t, "●") ||
		strings.HasPrefix(t, "Tests:") || strings.HasPrefix(t, "Test Suites:") ||
		strings.HasPrefix(t, "Snapshots:") || strings.HasPrefix(t, "Time:") ||
		reJestBlockTerm.MatchString(t) {
		return false
	}
	jb := ts.jest
	if m := reJestFrame.FindStringSubmatch(line); m != nil {
		file, ln := "", 0
		if m[2] != "" {
			file = m[2]
			ln, _ = atoiSafe(m[3])
		} else if m[5] != "" {
			file = m[5]
			ln, _ = atoiSafe(m[6])
		}
		if jb.file == "" && file != "" && !strings.HasPrefix(file, "node:") && !strings.HasPrefix(file, "internal/") {
			jb.file, jb.line = file, ln
		}
		return true
	}
	if m := reJestExpected.FindStringSubmatch(line); m != nil {
		if jb.expected == "" {
			jb.expected = strings.TrimSpace(m[1])
		}
		return true
	}
	if m := reJestReceived.FindStringSubmatch(line); m != nil {
		if jb.received == "" {
			jb.received = strings.TrimSpace(m[1])
		}
		return true
	}
	if m := reJestErrLine.FindStringSubmatch(line); m != nil {
		if jb.msg == "" {
			jb.msg = strings.TrimSpace(m[1] + ": " + m[2])
		}
		return true
	}
	return true
}

func (ts *testsState) finishJestBlock() {
	jb := ts.jest
	ts.jest = nil
	if jb == nil || jb.ignore {
		return
	}
	name := jestShortName(jb.name)
	if jb.suite {
		name = "test suite"
	}
	msg := jb.msg
	if jb.expected != "" {
		msg = "Expected: " + jb.expected
		if jb.received != "" {
			msg += " · Received: " + jb.received
		}
	}
	if msg == "" && jb.file == "" {
		// No evidence in the block; a ✕ line (if any) will record the test.
		return
	}
	ts.upsert(name, jb.file, jb.line, msg, jb.headerLine)
}

func (ts *testsState) cargoConsume(line string, no int) bool {
	t := strings.TrimSpace(line)
	if ts.cargoCur >= 0 && ts.cargoCur < len(ts.failures) {
		f := &ts.failures[ts.cargoCur]
		if m := reCargoPanicOld.FindStringSubmatch(t); m != nil {
			if f.File == "" {
				f.File = normalizePath(m[2])
				f.Line, _ = atoiSafe(m[3])
			}
			if f.Message == "" {
				f.Message = cleanMsg(m[1])
			}
			ts.cargoWaitMsg = false
			return true
		}
		if m := reCargoPanicNew.FindStringSubmatch(t); m != nil {
			if f.File == "" {
				f.File = normalizePath(m[1])
				f.Line, _ = atoiSafe(m[2])
			}
			ts.cargoWaitMsg = true
			return true
		}
		if ts.cargoWaitMsg && t != "" {
			if f.Message == "" {
				f.Message = cleanMsg(t)
			}
			ts.cargoWaitMsg = false
			return true
		}
		if strings.HasPrefix(t, "note: run with `RUST_BACKTRACE=1`") {
			return true
		}
	}
	return false
}

// testHints cheaply pre-filter lines before the test parser's many regexes.
var testHints = []string{
	"test", "fail", "passed", "pass:", "=== run", "--- ", "●", "✕", "✓", "✗", "×",
	"failures:", "running ", "---- ", "panicked", "snapshots:", "time:", " ok\t",
}

// feed processes one normalised line and reports whether the line belonged to
// a test-specific structure (and should not be deduplicated as noise).
func (ts *testsState) feed(p *Pipeline, line, low string, no int) bool {
	if ts.py != nil {
		if ts.pyConsume(line, no) {
			return true
		}
		ts.finishPyBlock()
	}
	if ts.jest != nil {
		if ts.jestConsume(line, no) {
			return true
		}
		ts.finishJestBlock()
	}
	if ts.cargoCur >= 0 {
		if ts.cargoConsume(line, no) {
			return true
		}
		ts.cargoCur = -1
		ts.cargoWaitMsg = false
	}
	if ts.py == nil && ts.jest == nil && ts.cargoCur < 0 {
		if !strings.HasPrefix(low, "ok ") && !strings.HasPrefix(low, "ok\t") && !containsAny(low, testHints) {
			return false
		}
	}

	t := strings.TrimSpace(line)

	// --- pytest ---
	if m := rePySectionStart.FindStringSubmatch(line); m != nil {
		ts.finishPyBlock()
		ts.py = &pyBlock{name: strings.TrimSpace(m[1]), headerLine: no}
		return true
	}
	if m := rePySummaryEq.FindStringSubmatch(line); m != nil && isPytestSummaryText(m[1]) {
		ts.setPytestSummary(m[1])
		return true
	}
	if m := rePySummaryPlain.FindStringSubmatch(t); m != nil {
		ts.setPytestSummary(m[1])
		return true
	}
	if m := rePyShort.FindStringSubmatch(t); m != nil {
		target := m[2]
		parts := strings.Split(target, "::")
		msg := ""
		if len(m) > 3 {
			msg = m[3]
		}
		ts.infer("pytest")
		ts.upsert(pyShortName(target), parts[0], 0, msg, no)
		return true
	}

	// --- jest ---
	if m := reJestBlockStart.FindStringSubmatch(line); m != nil {
		name := strings.TrimSpace(m[1])
		jb := &jestBlock{name: name, headerLine: no, ignore: strings.HasPrefix(name, "Console")}
		if strings.Contains(name, "Test suite failed to run") {
			jb.ignore = false
			jb.suite = true
		}
		ts.jest = jb
		return true
	}
	if m := reJestFailLine.FindStringSubmatch(line); m != nil {
		name := jestShortName(stripJestTime(m[1]))
		ts.infer("jest")
		ts.upsert(name, "", 0, "", no)
		return true
	}
	if m := reJestTests.FindStringSubmatch(t); m != nil {
		ts.infer("jest")
		ts.summaryLine = t
		ts.resetCounts()
		ts.parseCounts(m[1])
		return true
	}
	if reJestSuites.MatchString(t) || strings.HasPrefix(t, "Snapshots:") || strings.HasPrefix(t, "Time:") {
		ts.infer("jest")
		if !strings.HasPrefix(t, "Snapshots:") && len(ts.summaryExtra) < 3 {
			ts.summaryExtra = append(ts.summaryExtra, t)
		}
		return true
	}

	// --- cargo ---
	if m := reCargoTestLine.FindStringSubmatch(t); m != nil {
		ts.infer("cargo")
		if m[2] == "FAILED" {
			idx := ts.upsert(m[1], "", 0, "", no)
			ts.cargoCur = idx
			ts.cargoWaitMsg = false
		}
		return true
	}
	if m := reCargoStdout.FindStringSubmatch(t); m != nil {
		ts.infer("cargo")
		name := strings.TrimSpace(m[1])
		for i := range ts.failures {
			if ts.failures[i].Test == name {
				ts.cargoCur = i
				break
			}
		}
		return true
	}
	if strings.HasPrefix(t, "note: run with `RUST_BACKTRACE=1`") {
		return true
	}
	if m := reCargoResult.FindStringSubmatch(t); m != nil {
		ts.infer("cargo")
		ts.summaryLine = t
		ts.resetCounts()
		ts.parseCounts(m[1])
		return true
	}

	// --- gotest ---
	if m := reGoRun.FindStringSubmatch(t); m != nil {
		ts.sawGo = true
		ts.goFile, ts.goLine, ts.goMsg = "", 0, ""
		ts.goCur = -1
		return true
	}
	if m := reGoFail.FindStringSubmatch(t); m != nil {
		ts.sawGo = true
		idx := ts.upsert(m[1], ts.goFile, ts.goLine, ts.goMsg, no)
		ts.goCur = idx
		ts.goFile, ts.goLine, ts.goMsg = "", 0, ""
		return true
	}
	if m := reGoPass.FindStringSubmatch(t); m != nil {
		ts.sawGo = true
		ts.goFile, ts.goLine, ts.goMsg = "", 0, ""
		ts.goCur = -1
		return true
	}
	if m := reGoLogLine.FindStringSubmatch(line); m != nil {
		ts.goFile = m[1]
		ts.goLine, _ = atoiSafe(m[2])
		if ts.goMsg == "" && m[3] != "" {
			ts.goMsg = m[3]
		}
		if ts.goCur >= 0 && ts.goCur < len(ts.failures) {
			f := &ts.failures[ts.goCur]
			if f.File == "" {
				f.File = normalizePath(m[1])
				f.Line = ts.goLine
			}
			if f.Message == "" && m[3] != "" {
				f.Message = cleanMsg(m[3])
			}
		}
		return true
	}
	if ts.goCur >= 0 && ts.goCur < len(ts.failures) && strings.HasPrefix(line, " ") {
		f := &ts.failures[ts.goCur]
		if f.Message == "" && t != "" {
			f.Message = cleanMsg(t)
		}
		return true
	}
	if ts.sawGo || p.cfg.Kind == "gotest" {
		if m := reGoOKPkg.FindStringSubmatch(t); m != nil {
			ts.sawGo = true
			ts.okPkgs++
			ts.goCur = -1
			return true
		}
		if m := reGoFailPkg.FindStringSubmatch(t); m != nil {
			ts.sawGo = true
			ts.failPkgs++
			ts.goCur = -1
			return true
		}
		if t == "PASS" || t == "FAIL" {
			ts.goCur = -1
			return true
		}
	}

	return false
}

// finish closes open blocks and produces the TestSection, or nil when the
// output carries no test-related structure at all.
func (ts *testsState) finish(p *Pipeline) *TestSection {
	ts.finishPyBlock()
	ts.finishJestBlock()

	fw := ""
	switch p.cfg.Kind {
	case "pytest", "jest", "gotest", "cargo":
		fw = p.cfg.Kind
	default:
		fw = ts.inferFramework
	}

	// Synthetic summary for go test, which has no single summary line.
	if ts.sawGo || fw == "gotest" {
		if ts.failPkgs > 0 || ts.okPkgs > 0 {
			switch {
			case ts.failPkgs > 0 && ts.okPkgs > 0:
				ts.summaryLine = fmt.Sprintf("%d failed, %d ok packages", ts.failPkgs, ts.okPkgs)
			case ts.failPkgs > 0:
				if ts.failPkgs == 1 {
					ts.summaryLine = "1 package failed"
				} else {
					ts.summaryLine = fmt.Sprintf("%d packages failed", ts.failPkgs)
				}
			default:
				if ts.okPkgs == 1 {
					ts.summaryLine = "1 package ok"
				} else {
					ts.summaryLine = fmt.Sprintf("%d packages ok", ts.okPkgs)
				}
			}
		}
	}
	if ts.summaryLine == "" && len(ts.summaryCandidates) > 0 {
		ts.summaryLine = ts.summaryCandidates[len(ts.summaryCandidates)-1]
	}
	if ts.summaryLine == "" && len(ts.failures) == 0 && len(ts.summaryExtra) == 0 && !ts.sawGo {
		return nil
	}
	if fw == "" {
		fw = "tests"
	}
	totalFailed := ts.failed + ts.errors
	if totalFailed < len(ts.failures) {
		totalFailed = len(ts.failures)
	}
	if ts.failed == 0 && totalFailed == 0 && ts.passed > 0 && len(ts.failures) == 0 && fw != "pytest" && fw != "jest" && fw != "gotest" && fw != "cargo" {
		// pure generic "12 passed" style line: still a valid tests section
	}
	return &TestSection{
		Framework:    fw,
		SummaryLine:  ts.summaryLine,
		SummaryExtra: ts.summaryExtra,
		Failures:     ts.failures,
		TotalFailed:  totalFailed,
		TotalPassed:  ts.passed,
		TotalSkipped: ts.skipped,
		Dropped:      ts.dropped,
	}
}

func atoiSafe(s string) (int, error) {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, nil
}
