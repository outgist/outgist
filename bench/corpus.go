package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Question is a recall check attached to a benchmark case. A hit means any
// returned match line number is in ExpectedLines (hit@1 looks only at the first
// match, hit@3 at the first three).
type Question struct {
	Grep          string `json:"grep"`
	ExpectedLines []int  `json:"expected_lines"`
	Note          string `json:"note,omitempty"`
}

// CaseMeta is the JSONL annotation for one benchmark case.
type CaseMeta struct {
	ID            string     `json:"id"`
	Category      string     `json:"category"`
	Kind          string     `json:"kind"`
	Seed          int64      `json:"seed"`
	Encoding      string     `json:"encoding,omitempty"`
	TargetKB      int        `json:"target_kb"`
	ExitCode      int        `json:"exit_code"`
	RequiredFacts []string   `json:"required_facts"`
	Questions     []Question `json:"questions"`
}

// Case is a generated fixture plus its annotations.
type Case struct {
	CaseMeta
	Data []byte `json:"-"`
}

type builder struct {
	lines []string
	enc   string
}

func (b *builder) add(s string) int {
	b.lines = append(b.lines, s)
	return len(b.lines)
}

func (b *builder) addf(format string, a ...any) int {
	return b.add(fmt.Sprintf(format, a...))
}

func (b *builder) bytes() []byte {
	s := strings.Join(b.lines, "\n") + "\n"
	if b.enc == "gbk" {
		out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
		if err == nil {
			return out
		}
	}
	return []byte(s)
}

func qm(s string) string { return regexp.QuoteMeta(s) }

// baseFacts are the contract checks that apply to every digest: header
// metadata (exit code, bytes, lines, cut %, token savings, duration), the
// omission marker and the recall hint.
func baseFacts(exit int) []string {
	return []string{
		fmt.Sprintf(`(?m)^\[outgist [0-9a-f]{6}\] .+   exit %d   [\d.,]+ (B|KB|MB) / [\d,]+ lines -> [\d.,]+ (B|KB|MB)  \(~[\d.]+%% cut, ~[\d.]+[kM]? tokens saved\)   (\d+(\.\d+)?(ms|s)|m\d+s)$`, exit),
		`(?m)^omitted  [\d,]+ lines · [\d,]+ duplicate lines folded · \d+ stack frames · \d+ items not shown`,
		`outgist recall [0-9a-f]{6} --(grep|lines)`,
	}
}

func finishCase(id, category, kind string, seed int64, exit int, b *builder, facts []string, questions []Question) Case {
	data := b.bytes()
	enc := ""
	if b.enc != "" {
		enc = b.enc
	}
	meta := CaseMeta{
		ID: id, Category: category, Kind: kind, Seed: seed, Encoding: enc,
		TargetKB: len(data) / 1024, ExitCode: exit,
		RequiredFacts: append(baseFacts(exit), facts...),
		Questions:     questions,
	}
	return Case{CaseMeta: meta, Data: data}
}

func randHex(rng *rand.Rand, n int) string {
	const hex = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = hex[rng.Intn(len(hex))]
	}
	return string(b)
}

var errVariants = []struct{ typ, msg, key string }{
	{"AssertionError", "expected 401, got 200", "expected 401, got 200"},
	{"KeyError", "'refund_id'", "refund_id"},
	{"ValueError", "empty payload for order", "empty payload"},
	{"TimeoutError", "request timed out after 3000ms", "timed out after 3000ms"},
}

// ---------------- pytest ----------------

func genPytest(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nFailChoices := []int{0, 1, 2, 3, 5, 8, 12, 20}
	nFails := nFailChoices[(idx+int(seed%5))%len(nFailChoices)]
	nPassed := 90 + rng.Intn(320)
	scale := 1 + idx%4
	nWarnBlocks := (15 + rng.Intn(80)) * scale

	b := &builder{}
	b.add("============================= test session starts ==============================")
	b.add("platform linux -- Python 3.11.9, pytest-8.2.0, pluggy-1.5.0")
	b.addf("rootdir: /repo/project-%d", seed%17)
	b.addf("collected %d items", nPassed+nFails)
	for i := 0; i < nPassed; i++ {
		b.addf("tests/test_mod_%d.py::test_ok_%03d PASSED [ %3d%%]", i%9, i, (i*100)/(nPassed+nFails+1))
	}
	for w := 0; w < nWarnBlocks; w++ {
		b.add("tests/test_legacy.py::test_old_api")
		b.add("  /repo/pkg/legacy.py:12: DeprecationWarning: datetime.utcnow() is deprecated")
		b.add("    warnings.warn(msg, DeprecationWarning)")
	}

	type failRec struct {
		name, modPath, errType, msg string
		line, eLine, shortLine      int
	}
	var recs []failRec
	if nFails > 0 {
		b.add("=================================== FAILURES ===================================")
		for k := 0; k < nFails; k++ {
			v := errVariants[k%len(errVariants)]
			name := fmt.Sprintf("test_fail_%02d", k)
			mod := fmt.Sprintf("tests/test_mod_%d.py", (int(seed)+k*3)%9)
			line := 20 + k*7
			b.add("_________________________________ " + name + " __________________________________")
			b.add("    def " + name + "():")
			b.add("        resp = client.get(\"/api/orders\")")
			b.add(">       assert resp.status_code == 401")
			eLine := b.add("E       " + v.typ + ": " + v.msg)
			b.add("")
			b.addf("%s:%d: %s", mod, line, v.typ)
			recs = append(recs, failRec{name: name, modPath: mod, errType: v.typ, msg: v.msg, line: line, eLine: eLine})
		}
		b.add("=========================== short test summary info ============================")
		for i := range recs {
			k := recs[i]
			sl := b.addf("FAILED %s::%s - %s: %s", k.modPath, k.name, k.errType, k.msg)
			recs[i].shortLine = sl
		}
	}
	var summary, summaryFact string
	if nFails > 0 {
		summary = fmt.Sprintf("%d failed, %d passed, 8 warnings in %d.%02ds", nFails, nPassed, 12+int(seed%70), int(seed%100))
		summaryFact = summary
	} else {
		summary = fmt.Sprintf("%d passed, 8 warnings in %d.%02ds", nPassed, 5+int(seed%40), int(seed%100))
		summaryFact = summary
	}
	b.add("======================== " + summary + " ========================")

	facts := []string{qm(summaryFact), `warnings in \d+\.\d+s`}
	questions := []Question{}
	exit := 0
	if nFails > 0 {
		exit = 1
		f0 := recs[0]
		facts = append(facts, qm(fmt.Sprintf("%s:%d", f0.modPath, f0.line)), qm(f0.name), qm(f0.errType+": "+f0.msg))
		// eLine is the 1-based E line; the file:line line sits two lines below.
		exp := []int{f0.eLine + 2, f0.shortLine}
		questions = append(questions, Question{Grep: f0.name, ExpectedLines: exp, Note: "failure file:line and short summary line"})
		// Keyword question: every E line and short summary line mentioning the key.
		v0 := errVariants[0]
		var kexp []int
		for _, r := range recs {
			if r.msg == v0.msg {
				kexp = append(kexp, r.eLine, r.shortLine)
			}
		}
		questions = append(questions, Question{Grep: v0.key, ExpectedLines: kexp, Note: "all assertion lines with this message"})
	} else {
		facts = append(facts, `\d+ passed`)
		// First passing test name as recall question.
		questions = append(questions, Question{Grep: "test_ok_000", ExpectedLines: []int{5}, Note: "first PASSED progress line"})
	}
	return finishCase(fmt.Sprintf("pytest-%03d", idx), "pytest", "pytest", seed, exit, b, facts, questions)
}

// ---------------- jest ----------------

func genJest(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nPassSuites := 4 + rng.Intn(4)
	nFailSuiteChoices := []int{0, 1, 1, 2, 3, 4}
	nFailSuite := nFailSuiteChoices[idx%len(nFailSuiteChoices)]
	nPassTests := 25 + rng.Intn(40) // per suite
	nPassScale := 1 + idx%3
	b := &builder{}
	type jFail struct {
		name, suitePath string
		line, tickLine  int
		blockLine       int
		expectedLine    int
		kind            int // 0 Expected/Received, 1 TypeError
	}
	var fails []jFail
	totalPass := 0
	totalFail := 0

	// Suite list lines
	for s := 0; s < nPassSuites; s++ {
		b.addf(" PASS  src/suite_%d/pass_%d.test.js", s, s)
	}
	for s := 0; s < nFailSuite; s++ {
		b.addf(" FAIL  src/auth/auth_%d.test.js", s)
	}
	// Verbose per-test lines (the bulk of large outputs).
	for s := 0; s < nPassSuites; s++ {
		for t := 0; t < nPassTests*nPassScale; t++ {
			b.addf("  ✓ works case %d of suite %d (%d ms)", t, s, 1+(t+s)%9)
			totalPass++
		}
	}
	for s := 0; s < nFailSuite; s++ {
		nF := 1 + (s+int(seed))%2
		for k := 0; k < nF; k++ {
			name := fmt.Sprintf("rejects expired token %d_%d", s, k)
			line := 30 + s*11 + k*5
			tick := b.addf("  ✕ %s (%d ms)", name, 5+(s+k)%20)
			totalFail++
			kind := 0
			if (s+k)%3 == 1 {
				kind = 1
			}
			fails = append(fails, jFail{name: name, suitePath: fmt.Sprintf("src/auth/auth_%d.test.js", s), line: line, tickLine: tick, kind: kind})
		}
		for t := 0; t < nPassTests*nPassScale; t++ {
			b.addf("  ✓ refreshes token %d of suite %d (%d ms)", t, s, 1+(t+s)%9)
			totalPass++
		}
	}
	// Failure detail blocks (placed after the list so the parser has to merge).
	for i := range fails {
		f := &fails[i]
		f.blockLine = b.addf("  ● Auth › %s", f.name)
		switch f.kind {
		case 0:
			b.add("    expect(received).toBe(expected)")
			f.expectedLine = b.add("    Expected: 401")
			b.add("    Received: 200")
			b.add("      42 |   const res = await login(user);")
			b.add("    > 43 |   expect(res.status).toBe(401);")
			b.addf("      at Object.<anonymous> (%s:%d:24)", f.suitePath, f.line)
		case 1:
			b.add("    TypeError: Cannot read properties of undefined (reading 'session')")
			b.add("      31 |   const session = cache.get(userId);")
			b.addf("      at getSession (%s:%d:18)", f.suitePath, f.line)
		}
	}
	b.addf("Test Suites: %d failed, %d passed, %d total", nFailSuite, nPassSuites, nFailSuite+nPassSuites)
	b.addf("Tests:       %d failed, %d passed, %d total", totalFail, totalPass, totalFail+totalPass)
	b.add("Snapshots:   0 total")
	b.add("Time:        3.214 s, estimated 4 s")

	exit := 0
	if totalFail > 0 {
		exit = 1
	}
	facts := []string{
		qm(fmt.Sprintf("%d failed, %d passed, %d total", totalFail, totalPass, totalFail+totalPass)),
		qm(fmt.Sprintf("Test Suites: %d failed", nFailSuite)),
	}
	questions := []Question{}
	if totalFail > 0 {
		f0 := fails[0]
		facts = append(facts, qm(fmt.Sprintf("%s:%d", f0.suitePath, f0.line)), qm(f0.name))
		questions = append(questions, Question{Grep: f0.name, ExpectedLines: []int{f0.tickLine, f0.blockLine}, Note: "test line + failure block header"})
		// Every Expected: 401 line (non-indexed -> exercises scan fallback).
		var exp []int
		for _, f := range fails {
			if f.kind == 0 {
				exp = append(exp, f.expectedLine)
			}
		}
		if len(exp) > 0 {
			facts = append(facts, `Expected: 401`)
			questions = append(questions, Question{Grep: "Expected: 401", ExpectedLines: exp, Note: "non-indexed assertion detail (full scan)"})
		}
	} else {
		questions = append(questions, Question{Grep: "works case 0 of suite 0", ExpectedLines: []int{}, Note: "filled below"})
	}
	if totalFail == 0 {
		// Find the first ✓ line for the question.
		firstTick := 0
		for i, l := range b.lines {
			if strings.Contains(l, "works case 0 of suite 0") {
				firstTick = i + 1
				break
			}
		}
		questions[0].ExpectedLines = []int{firstTick}
	}
	return finishCase(fmt.Sprintf("jest-%03d", idx), "jest", "jest", seed, exit, b, facts, questions)
}

// ---------------- gotest ----------------

func genGotest(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	failChoices := []int{0, 1, 2, 3, 5}
	nFail := failChoices[idx%len(failChoices)]
	nOKPkgs := 2 + rng.Intn(4)
	nTests := 120 + rng.Intn(260)
	b := &builder{}
	type gFail struct {
		name, msg, file string
		line            int
		runLine         int
		failLine        int
		msgLine         int
	}
	var fails []gFail
	firstRunLine := 0
	// Passing tests across a couple of packages.
	for i := 0; i < nTests; i++ {
		r := b.addf("=== RUN   TestOK_%d_%d", i%3, i)
		if firstRunLine == 0 {
			firstRunLine = r
		}
		b.addf("--- PASS: TestOK_%d_%d (0.00s)", i%3, i)
		if i%7 == 0 {
			b.addf("    util_test.go:%d: step %d completed", 10+i%40, i)
		}
	}
	for k := 0; k < nFail; k++ {
		name := fmt.Sprintf("TestParseError_%d", k)
		line := 40 + k*3
		msg := fmt.Sprintf("expected token ')' but got ']' (case %d)", k)
		run := b.addf("=== RUN   %s", name)
		ml := b.addf("    parser_test.go:%d: %s", line, msg)
		fl := b.addf("--- FAIL: %s (0.00s)", name)
		fails = append(fails, gFail{name: name, msg: msg, file: "parser_test.go", line: line, runLine: run, failLine: fl, msgLine: ml})
	}
	b.add("FAIL")
	failPkgs := 0
	if nFail > 0 {
		b.addf("FAIL\texample.com/app/parser\t0.023s")
		failPkgs = 1
	}
	for p := 0; p < nOKPkgs; p++ {
		b.addf("ok  \texample.com/app/pkg_%d\t0.0%ds", p, 10+p)
	}
	exit := 0
	if nFail > 0 {
		exit = 1
	}
	var summary string
	if failPkgs > 0 {
		summary = fmt.Sprintf("%d failed, %d ok packages", failPkgs, nOKPkgs)
	} else {
		summary = fmt.Sprintf("%d packages ok", nOKPkgs)
	}
	facts := []string{qm(summary)}
	questions := []Question{}
	if nFail > 0 {
		f0 := fails[0]
		facts = append(facts, qm(f0.name), qm(fmt.Sprintf("parser_test.go:%d", f0.line)), qm("expected token ')'"))
		questions = append(questions, Question{Grep: f0.name, ExpectedLines: []int{f0.runLine, f0.failLine}, Note: "=== RUN and --- FAIL lines"})
		var exp []int
		for _, f := range fails {
			exp = append(exp, f.msgLine)
		}
		questions = append(questions, Question{Grep: "expected token ')'", ExpectedLines: exp, Note: "test log lines"})
	} else {
		facts = append(facts, "packages ok")
		questions = append(questions, Question{Grep: "TestOK_0_0", ExpectedLines: []int{firstRunLine, firstRunLine + 1}, Note: "first RUN/PASS pair"})
	}
	return finishCase(fmt.Sprintf("gotest-%03d", idx), "go", "gotest", seed, exit, b, facts, questions)
}

// ---------------- cargo test ----------------

func genCargoTest(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	failChoices := []int{0, 1, 2, 3}
	nFail := failChoices[idx%len(failChoices)]
	nOK := 90 + rng.Intn(200)
	b := &builder{}
	b.addf("   Compiling shop-core v0.4.%d (/repo/shop-core)", seed%9)
	b.add("    Finished `test` profile [unoptimized + debuginfo] target(s) in 0.52s")
	b.addf("     Running unittests src/lib.rs (target/debug/deps/shop_core-%s)", randHex(rng, 8))
	b.addf("running %d tests", nOK+nFail)

	type cFail struct {
		name, msg, file string
		line            int
		testLine        int
		stdoutLine      int
		panicLine       int
		msgLine         int
	}
	var fails []cFail
	firstOKLine := 0
	for i := 0; i < nOK; i++ {
		l := b.addf("test tests::parse_ok_%03d ... ok", i)
		if firstOKLine == 0 {
			firstOKLine = l
		}
	}
	for k := 0; k < nFail; k++ {
		name := fmt.Sprintf("tests::parse_error_%d", k)
		line := 42 + k*7
		msg := fmt.Sprintf("expected token ')' but got ']' (case %d)", k)
		tl := b.addf("test %s ... FAILED", name)
		fails = append(fails, cFail{name: name, msg: msg, file: "src/parser.rs", line: line, testLine: tl})
	}
	b.add("")
	b.add("failures:")
	for k := range fails {
		f := &fails[k]
		b.add("")
		f.stdoutLine = b.addf("---- %s stdout ----", f.name)
		f.panicLine = b.addf("thread '%s' panicked at %s:%d:9:", f.name, f.file, f.line)
		f.msgLine = b.add(f.msg)
		b.add("note: run with `RUST_BACKTRACE=1` environment variable to display a backtrace")
	}
	b.add("")
	b.add("failures:")
	for _, f := range fails {
		b.add("    " + f.name)
	}
	exit := 0
	var summary string
	if nFail > 0 {
		exit = 1
		summary = fmt.Sprintf("test result: FAILED. %d passed; %d failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.12s", nOK, nFail)
	} else {
		summary = fmt.Sprintf("test result: ok. %d passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.10s", nOK)
	}
	b.add(summary)

	// The full summary line and its first clause are both required facts.
	facts := []string{qm(strings.SplitN(summary, ";", 2)[0])}
	questions := []Question{}
	if nFail > 0 {
		f0 := fails[0]
		facts = append(facts, qm(f0.name), qm(fmt.Sprintf("%s:%d", f0.file, f0.line)), qm("expected token ')'"))
		questions = append(questions, Question{Grep: f0.name, ExpectedLines: []int{f0.testLine, f0.panicLine}, Note: "test FAILED line and panic header"})
		var exp []int
		for _, f := range fails {
			exp = append(exp, f.msgLine)
		}
		questions = append(questions, Question{Grep: "expected token ')'", ExpectedLines: exp, Note: "panic message lines (scan fallback)"})
	} else {
		facts = append(facts, `test result: ok`)
		questions = append(questions, Question{Grep: "tests::parse_ok_000", ExpectedLines: []int{firstOKLine}, Note: "first test ok line"})
	}
	return finishCase(fmt.Sprintf("cargo-%03d", idx), "rust", "cargo", seed, exit, b, facts, questions)
}

// ---------------- rustc compile diagnostics ----------------

func genCargoCompile(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nErr := 14 + rng.Intn(36)
	nWarn := 3 + rng.Intn(5)
	nFiles := 4 + rng.Intn(3)
	b := &builder{}
	b.addf("   Compiling shop-core v0.4.%d (/repo/shop-core)", seed%9)
	for w := 0; w < nWarn; w++ {
		b.addf("warning: unused variable: `cache_%d`", w)
		b.addf(" --> src/cache_%d.rs:%d:9", w%nFiles, 6+w*5)
		b.add("  |")
		b.addf("%d |     let cache_%d = load();", 6+w*5, w)
		b.add("  |         ^^^^^ help: if this is intentional, prefix it with an underscore")
		b.add("  |")
		b.add("  = note: `#[warn(unused_variables)]` on by default")
		b.add("")
	}
	var e0308Lines, e0425Lines []int
	firstLoc := ""
	firstLocLine := 0
	for k := 0; k < nErr; k++ {
		file := fmt.Sprintf("src/module_%d.rs", (k+int(seed))%nFiles)
		line := 10 + k*3
		if k%4 == 0 {
			b.add("error[E0425]: cannot find value `item_ctx` in this scope")
			l := b.addf(" --> %s:%d:5", file, line)
			if firstLoc == "" {
				firstLoc = fmt.Sprintf("%s:%d", file, line)
				firstLocLine = l
			}
			b.add("  |")
			b.addf("%d |     let total = item_ctx + %d;", line, k)
			b.add("  |                 ^^^^^^^^ not found in this scope")
			e0425Lines = append(e0425Lines, l-1)
		} else {
			b.add("error[E0308]: mismatched types")
			l := b.addf(" --> %s:%d:5", file, line)
			if firstLoc == "" {
				firstLoc = fmt.Sprintf("%s:%d", file, line)
				firstLocLine = l
			}
			b.add("  |")
			b.addf("%d |     let total: i32 = compute(%d);", line, k)
			b.add("  |                        ^^^^^^^ expected `i32`, found `usize`")
			e0308Lines = append(e0308Lines, l-1)
		}
		b.add("  |")
	}
	_ = firstLocLine
	b.addf("error: could not compile `shop-core` (lib) due to %d previous errors", nErr)

	facts := []string{
		fmt.Sprintf(`diagnostics \(\d+ total in \d+ files`),
		qm("error[E0308]: mismatched types"),
		qm(firstLoc),
		qm(fmt.Sprintf("due to %d previous errors", nErr)),
	}
	questions := []Question{
		{Grep: "E0308", ExpectedLines: e0308Lines, Note: "all E0308 diagnostic headers"},
	}
	if len(e0425Lines) > 0 {
		questions = append(questions, Question{Grep: "cannot find value", ExpectedLines: e0425Lines, Note: "all E0425 diagnostic headers"})
	}
	return finishCase(fmt.Sprintf("rustc-%03d", idx), "rust", "cargo", seed, 1, b, facts, questions)
}

// ---------------- stack traces ----------------

func genStackPython(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nBlocks := 1 + int(seed%3)
	nFrames := 70 + rng.Intn(110)
	msg := fmt.Sprintf("KeyError: 'refund_id_%d'", seed)
	b := &builder{}
	var excLines, lastFrameLines []int
	for blk := 0; blk < nBlocks; blk++ {
		b.add("Traceback (most recent call last):")
		for i := 0; i < nFrames; i++ {
			line := 100 + i + blk
			p := fmt.Sprintf("/usr/lib/python3.11/site-packages/pkg_%d/mod_%d.py", i%13, i)
			if i == nFrames-1 {
				p = fmt.Sprintf("/srv/app/services/handler_%d.py", seed%50)
				lf := b.addf("  File %q, line %d, in run_handler", p, line)
				lastFrameLines = append(lastFrameLines, lf)
				b.add("    return inner_call()")
				continue
			}
			b.addf("  File %q, line %d, in func_%d", p, line, i%17)
			b.add("    return inner()")
		}
		excLines = append(excLines, b.add(msg))
		b.add("")
	}
	lastLine := 100 + nFrames - 1
	facts := []string{
		qm(msg),
		qm(fmt.Sprintf("handler_%d.py", seed%50)),
		`frames omitted`,
	}
	questions := []Question{
		{Grep: fmt.Sprintf("refund_id_%d", seed), ExpectedLines: excLines, Note: "exception lines"},
		{Grep: fmt.Sprintf("handler_%d.py", seed%50), ExpectedLines: lastFrameLines, Note: "retained bottom frames (scan fallback)"},
	}
	_ = lastLine
	return finishCase(fmt.Sprintf("stack-py-%03d", idx), "stack", "stack", seed, 1, b, facts, questions)
}

func genStackJava(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nFrames := 120 + rng.Intn(180)
	orderID := 10000 + int(seed)
	topMsg := fmt.Sprintf("java.lang.IllegalStateException: order %d is locked", orderID)
	causedMsg := "java.sql.SQLTimeoutException: lock wait timeout after 3000ms"
	b := &builder{}
	headLine := b.add("Exception in thread \"main\" " + topMsg)
	frameLineCall5, lockLine := 0, 0
	for i := 0; i < nFrames; i++ {
		var fl int
		if i == 2 {
			fl = b.add("\tat com.example.order.OrderService.lock(OrderService.java:88)")
			lockLine = fl
		} else {
			fl = b.addf("\tat com.example.pkg.Deep.call_%d(Deep.java:%d)", i, i+1)
			if i == 5 {
				frameLineCall5 = fl
			}
		}
	}
	// A Caused by chain adds context and more frames.
	b.add("Caused by: " + causedMsg)
	for i := 0; i < 40; i++ {
		b.addf("\tat com.example.cache.CacheLoader.load_%d(CacheLoader.java:%d)", i, i+10)
	}
	b.add("\t... 12 more")
	// A second exception block for extra volume.
	b.add("")
	b.add("Exception in thread \"worker-1\" java.lang.RuntimeException: worker crashed while syncing")
	for i := 0; i < 60; i++ {
		b.addf("\tat com.example.worker.Job.runStep_%d(Job.java:%d)", i, i+5)
	}
	b.add("")

	facts := []string{
		qm(fmt.Sprintf("IllegalStateException: order %d is locked", orderID)),
		qm("OrderService.java:88"),
		qm("Caused by: " + causedMsg),
		`frames omitted`,
	}
	questions := []Question{
		{Grep: fmt.Sprintf("order %d is locked", orderID), ExpectedLines: []int{headLine}, Note: "exception header"},
		{Grep: "com.example.pkg.Deep.call_5", ExpectedLines: []int{frameLineCall5}, Note: "stack frame line"},
		{Grep: "OrderService.java:88", ExpectedLines: []int{lockLine}, Note: "top frame in workspace-like service"},
	}
	return finishCase(fmt.Sprintf("stack-java-%03d", idx), "stack", "stack", seed, 1, b, facts, questions)
}

func genStackNode(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nFrames := 80 + rng.Intn(160)
	errLine := fmt.Sprintf("TypeError: Cannot read properties of undefined (reading 'token_%d')", seed)
	b := &builder{}
	head := b.add(errLine)
	b.addf("    at getToken_%d (/srv/app/src/auth/token_%d.js:12:20)", seed, seed)
	modIdx := nFrames / 2
	var modLine int
	for i := 0; i < nFrames; i++ {
		if i == modIdx {
			modLine = b.addf("    at helper_%d (/srv/app/node_modules/mod_%d/index.js:%d:%d)", i, i, 10+i, 4+i%9)
			continue
		}
		b.addf("    at helper_%d (/srv/app/node_modules/mod_%d/index.js:%d:%d)", i, i, 10+i, 4+i%9)
	}
	srv := b.add("    at Object.<anonymous> (/srv/app/src/server.js:88:10)")
	b.add("    at process.processTicksAndRejections (node:internal/process/task_queues:95:5)")
	b.add("")

	facts := []string{
		qm(fmt.Sprintf("token_%d", seed)),
		qm("/srv/app/src/server.js:88"),
		`frames omitted`,
	}
	questions := []Question{
		{Grep: fmt.Sprintf("token_%d", seed), ExpectedLines: []int{head, 2}, Note: "error line and top frame path"},
		{Grep: fmt.Sprintf("mod_%d/index.js", modIdx), ExpectedLines: []int{modLine}, Note: "mid stack frame"},
	}
	_ = srv
	return finishCase(fmt.Sprintf("stack-node-%03d", idx), "stack", "stack", seed, 1, b, facts, questions)
}

// ---------------- diff ----------------

func genDiff(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	nFiles := 12 + rng.Intn(48)
	scale := 1 + idx%3
	b := &builder{}
	totalAdd, totalRem := 0, 0
	topPath := fmt.Sprintf("src/orders/order_handler_%d.go", seed)
	var topHunkLines []int
	var topPathLines []int
	for f := 0; f < nFiles; f++ {
		path := fmt.Sprintf("pkg/module_%d/file_%d.go", f%11, f)
		adds, dels := 2+rng.Intn(8), rng.Intn(4)
		ctx := fmt.Sprintf("func helper_%d() {", f)
		if f == 0 {
			path = topPath
			adds, dels = 60*scale, 15*scale
			ctx = fmt.Sprintf("func HandleOrder_%d() {", seed)
		}
		b.addf("diff --git a/%s b/%s", path, path)
		if f == 0 {
			topPathLines = append(topPathLines, len(b.lines))
		}
		b.addf("index %s..%s 100644", randHex(rng, 7), randHex(rng, 7))
		b.addf("--- a/%s", path)
		if f == 0 {
			topPathLines = append(topPathLines, len(b.lines))
		}
		b.addf("+++ b/%s", path)
		if f == 0 {
			topPathLines = append(topPathLines, len(b.lines))
		}
		if f == 0 {
			nHunks := 3
			hunkStarts := []int{10, 80, 150}
			hunkCtx := []string{
				fmt.Sprintf("func HandleOrder_%d() {", seed),
				fmt.Sprintf("if err := HandleOrder_%d(ctx); err != nil {", seed),
				fmt.Sprintf("func validateOrder_%d() error {", seed),
			}
			for h := 0; h < nHunks; h++ {
				hl := b.addf("@@ -%d,7 +%d,9 @@ %s", hunkStarts[h], hunkStarts[h], hunkCtx[h])
				topHunkLines = append(topHunkLines, hl)
				nA := adds / nHunks
				nD := dels / nHunks
				for i := 0; i < nA; i++ {
					b.addf("+\tif err := step_%d_%d(); err != nil { return err }", h, i)
					totalAdd++
				}
				for i := 0; i < nD; i++ {
					b.addf("-\toldCall_%d_%d()", h, i)
					totalRem++
				}
				b.add(" \treturn nil")
			}
			continue
		}
		b.addf("@@ -1,4 +1,%d @@ %s", adds+1, ctx)
		for i := 0; i < adds; i++ {
			b.addf("+\tprintln(\"change %d-%d\")", f, i)
			totalAdd++
		}
		for i := 0; i < dels; i++ {
			b.addf("-\tprintln(\"old %d-%d\")", f, i)
			totalRem++
		}
	}
	summary := fmt.Sprintf("%d files changed, +%d -%d", nFiles, totalAdd, totalRem)
	facts := []string{
		qm(summary),
		qm(fmt.Sprintf("diff (%d files changed, +%d -%d; hunks shown for top 3 files by churn)", nFiles, totalAdd, totalRem)),
		qm(fmt.Sprintf("@@ -80,7 +80,9 @@ if err := HandleOrder_%d(ctx); err != nil {", seed)),
		qm(topPath),
	}
	questions := []Question{
		{Grep: fmt.Sprintf("HandleOrder_%d", seed), ExpectedLines: topHunkLines, Note: "hunk headers of the most-changed file"},
		{Grep: topPath, ExpectedLines: topPathLines, Note: "diff header path lines"},
	}
	return finishCase(fmt.Sprintf("diff-%03d", idx), "diff", "diff", seed, 0, b, facts, questions)
}

// ---------------- JSON ----------------

func genJSON(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	rootArray := idx%5 == 0
	nItems := 40 + rng.Intn(260)
	if idx%4 == 1 {
		nItems = 300 + rng.Intn(400)
	}
	reqID := fmt.Sprintf("req-%d-%s", seed, randHex(rng, 6))
	email0 := fmt.Sprintf("user0-%d@example.com", seed)

	type order struct {
		OrderID int     `json:"orderId"`
		Amount  float64 `json:"amount"`
	}
	type item struct {
		ID     int      `json:"id"`
		Name   string   `json:"name"`
		Email  string   `json:"email"`
		Status string   `json:"status"`
		Bio    string   `json:"bio"`
		Tags   []string `json:"tags"`
		Orders []order  `json:"orders"`
	}
	items := make([]item, nItems)
	for i := range items {
		st := "active"
		if i%3 == 0 {
			st = "disabled"
		}
		bio := strings.Repeat("这是一个用于测试压缩的较长个人简介。", 3+rng.Intn(9))
		items[i] = item{
			ID: i + 1, Name: fmt.Sprintf("用户%d", i), Email: fmt.Sprintf("user%d-%d@example.com", i, seed),
			Status: st, Bio: bio, Tags: []string{"user", "beta", fmt.Sprintf("tier-%d", i%4)},
			Orders: []order{{OrderID: i*10 + 1, Amount: float64(i)*1.5 + 0.5}, {OrderID: i*10 + 2, Amount: 99.0}},
		}
	}
	var obj any
	if rootArray {
		obj = items
	} else {
		obj = map[string]any{
			"meta": map[string]any{
				"total": nItems, "page": 1, "requestId": reqID, "generatedAt": "2026-12-26T10:00:00+08:00",
			},
			"pagination": map[string]any{"limit": 50, "offset": 0, "hasMore": true},
			"data":       items,
		}
	}
	pretty, _ := jsonMarshalIndent(obj)
	b := &builder{}
	bs := string(pretty)
	bs = strings.TrimSuffix(bs, "\n")
	b.lines = strings.Split(bs, "\n")

	// Locate raw lines for questions / facts.
	reqLine := 0
	emailLine := 0
	for i, l := range b.lines {
		if strings.Contains(l, reqID) {
			reqLine = i + 1
		}
		if strings.Contains(l, email0) && emailLine == 0 {
			emailLine = i + 1
		}
	}
	if rootArray {
		facts := []string{
			"JSON document",
			qm(fmt.Sprintf("[%d items]", nItems)),
			"first: {bio, email, id, name, orders, status, tags}",
		}
		questions := []Question{
			{Grep: email0, ExpectedLines: []int{emailLine}, Note: "raw JSON field line (scan fallback)"},
		}
		return finishCase(fmt.Sprintf("json-%03d", idx), "json", "json", seed, 0, b, facts, questions)
	}
	facts := []string{
		"JSON object · top-level: data, meta, pagination",
		qm(fmt.Sprintf("data: [%d items] first: {bio, email, id, name, orders, status, tags}", nItems)),
		qm(reqID),
		qm(fmt.Sprintf("total: %d", nItems)),
	}
	questions := []Question{
		{Grep: reqID, ExpectedLines: []int{reqLine}, Note: "requestId raw line (scan fallback)"},
		{Grep: email0, ExpectedLines: []int{emailLine}, Note: "first item email raw line"},
	}
	return finishCase(fmt.Sprintf("json-%03d", idx), "json", "json", seed, 0, b, facts, questions)
}

// ---------------- kubectl describe ----------------

func genKubectl(idx int, seed int64) Case {
	rng := rand.New(rand.NewSource(seed))
	pod := fmt.Sprintf("api-gateway-%d-%s-%s", 7000+seed%900, randHex(rng, 8), randHex(rng, 5))
	nEvents := 60 + rng.Intn(160)
	nAnno := 20 + rng.Intn(40)
	b := &builder{}
	b.add("Name:         " + pod)
	b.add("Namespace:    prod")
	b.add("Priority:     0")
	b.add("Node:         node-17/10.0.3.17")
	b.add("Start Time:   Sat, 26 Dec 2026 10:00:00 +0800")
	b.add("Labels:       app=api-gateway")
	b.add("              pod-template-hash=7d9f8c6b5")
	b.add("Annotations:  checksum/config: " + randHex(rng, 16))
	for i := 0; i < nAnno; i++ {
		b.addf("              kubectl.kubernetes.io/annotation-%d: value-%s", i, randHex(rng, 12))
	}
	b.add("Status:       Running")
	b.add("IP:           10.244.3.18")
	b.add("Containers:")
	b.add("  api-gateway:")
	b.add("    Container ID:   containerd://" + randHex(rng, 24))
	b.add("    Image:          registry.local/api-gateway:1.24.3")
	b.add("    State:          Waiting")
	reasonLine := b.add("      Reason:       CrashLoopBackOff")
	b.add("    Last State:     Terminated")
	oomLine := b.add("      Reason:       OOMKilled")
	b.add("      Exit Code:    137")
	b.addf("    Restart Count:  %d", 9+seed%20)
	b.add("    Liveness:       http-get http://:8080/healthz delay=10s timeout=1s period=10s")
	b.add("    Readiness:      http-get http://:8080/readyz delay=5s timeout=1s period=5s")
	b.add("Conditions:")
	b.add("  Type              Status")
	b.add("  Initialized       True")
	b.add("  Ready             False")
	b.add("  ContainersReady   False")
	b.add("  PodScheduled      True")
	b.add("Volumes:")
	for i := 0; i < 5; i++ {
		b.addf("  config-%d:", i)
		b.addf("    Type:       ConfigMap")
		b.addf("    Name:       api-gateway-config-%d", i)
	}
	b.add("QoS Class:      Burstable")
	b.add("Events:")
	b.add("  Type     Reason     Age                  From               Message")
	b.add("  ----     ------     ----                 ----               -------")
	reasons := []struct{ typ, reason, msg string }{
		{"Warning", "BackOff", "Back-off restarting failed container api-gateway in pod " + pod},
		{"Warning", "Unhealthy", "Liveness probe failed: HTTP probe failed with statuscode: 503"},
		{"Warning", "Failed", "Error: ErrImagePull"},
		{"Warning", "Failed", "Failed to pull image \"registry.local/api-gateway:1.24.3\": rpc error"},
		{"Normal", "Pulled", "Successfully pulled image \"registry.local/api-gateway:1.24.3\""},
		{"Normal", "Created", "Created container api-gateway"},
		{"Normal", "Started", "Started container api-gateway"},
	}
	counts := []int{142, 90, 20, 7, 6, 5, 4}
	var eventLines []int
	for i := 0; i < nEvents; i++ {
		r := reasons[i%len(reasons)]
		age := fmt.Sprintf("%dm", 1+i%50)
		evl := b.addf("  %-8s %-10s %s (x%d over 47m)   kubelet            %s", r.typ, r.reason, age, counts[i%len(counts)]+i/20, r.msg)
		eventLines = append(eventLines, evl)
	}
	exit := 1
	facts := []string{
		qm("CrashLoopBackOff"),
		qm("OOMKilled"),
		qm("Error: ErrImagePull"),
		qm("Failed to pull image"),
	}
	questions := []Question{
		{Grep: "CrashLoopBackOff", ExpectedLines: []int{reasonLine}, Note: "container state reason"},
		{Grep: "OOMKilled", ExpectedLines: []int{oomLine}, Note: "last state reason"},
	}
	_ = eventLines
	return finishCase(fmt.Sprintf("kubectl-%03d", idx), "kubectl", "text", seed, exit, b, facts, questions)
}

// ---------------- Chinese logs (UTF-8 and GBK) ----------------

func genChineseLog(idx int, seed int64, gbk bool) Case {
	rng := rand.New(rand.NewSource(seed))
	nOrders := 500 + rng.Intn(1800)
	nErr := 2 + rng.Intn(6)
	b := &builder{}
	if gbk {
		b.enc = "gbk"
	}
	var errLines, warnLines []int
	orderAt := func(i int) int {
		switch i {
		case 0:
			return 55
		case 1:
			return 320
		case 2:
			return 700
		case 3:
			return 990
		default:
			return 1100 + i*70
		}
	}
	errIdx := 0
	for i := 0; i < nOrders; i++ {
		ts := fmt.Sprintf("2026-12-26 10:%02d:%02d", (i/60)%60, i%60)
		if i == nErr || (errIdx < nErr && i == orderAt(errIdx)) {
			ol := b.addf("%s 错误 订单处理失败: 数据库连接超时 (订单号 20261226%06d)", ts, 1000+orderAt(errIdx))
			errLines = append(errLines, ol)
			b.addf("%s 异常堆栈: java.sql.SQLTimeoutException: 连接超时 after 3000ms (order=20261226%06d)", ts, 1000+orderAt(errIdx))
			errIdx++
		}
		if i%45 == 7 {
			wl := b.addf("%s 警告 库存不足，商品编号 SKU-%d-%04d 剩余 0 件，触发降级", ts, seed%97, i)
			warnLines = append(warnLines, wl)
		}
		b.addf("%s 信息 订单同步任务开始，批次号 20261226%06d", ts, i+1)
	}
	b.addf("2026-12-26 10:59:00 信息 共处理 %d 条订单，失败 %d 条", nOrders, nErr)

	facts := []string{
		qm("订单处理失败: 数据库连接超时"),
		qm("java.sql.SQLTimeoutException: 连接超时"),
		qm("库存不足"),
		qm(fmt.Sprintf("共处理 %d 条订单，失败 %d 条", nOrders, nErr)),
	}
	questions := []Question{
		{Grep: "订单处理失败", ExpectedLines: errLines, Note: "Chinese error log lines"},
		{Grep: "库存不足", ExpectedLines: warnLines, Note: "repeated Chinese warning lines"},
	}
	name := "zh-utf8"
	if gbk {
		name = "zh-gbk"
	}
	return finishCase(fmt.Sprintf("%s-%03d", name, idx), "chinese", "log", seed, 1, b, facts, questions)
}

// jsonMarshalIndent renders JSON like encoding/json with HTML escaping off and
// a trailing newline (strip it when reusing the text).
func jsonMarshalIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// GenerateAll builds the 300-case corpus deterministically.
func GenerateAll() []Case {
	var cases []Case
	// 1. pytest — 60
	for i := 0; i < 60; i++ {
		cases = append(cases, genPytest(i, int64(1000+i*37)))
	}
	// 2. jest — 50
	for i := 0; i < 50; i++ {
		cases = append(cases, genJest(i, int64(2000+i*41)))
	}
	// 3. go test — 20
	for i := 0; i < 20; i++ {
		cases = append(cases, genGotest(i, int64(3000+i*43)))
	}
	// 4. cargo test — 12 and rustc diagnostics — 8
	for i := 0; i < 12; i++ {
		cases = append(cases, genCargoTest(i, int64(4000+i*47)))
	}
	for i := 0; i < 8; i++ {
		cases = append(cases, genCargoCompile(i, int64(4500+i*53)))
	}
	// 5. stack traces — 50 (20 python, 15 java, 15 node)
	for i := 0; i < 20; i++ {
		cases = append(cases, genStackPython(i, int64(5000+i*59)))
	}
	for i := 0; i < 15; i++ {
		cases = append(cases, genStackJava(i, int64(5500+i*61)))
	}
	for i := 0; i < 15; i++ {
		cases = append(cases, genStackNode(i, int64(5800+i*67)))
	}
	// 6. diff — 20, JSON — 20, kubectl — 20
	for i := 0; i < 20; i++ {
		cases = append(cases, genDiff(i, int64(6000+i*71)))
	}
	for i := 0; i < 20; i++ {
		cases = append(cases, genJSON(i, int64(6500+i*73)))
	}
	for i := 0; i < 20; i++ {
		cases = append(cases, genKubectl(i, int64(7000+i*79)))
	}
	// 7. Chinese logs — 40 (20 UTF-8, 20 GBK)
	for i := 0; i < 20; i++ {
		cases = append(cases, genChineseLog(i, int64(7500+i*83), false))
	}
	for i := 0; i < 20; i++ {
		cases = append(cases, genChineseLog(i, int64(7900+i*89), true))
	}
	return cases
}
