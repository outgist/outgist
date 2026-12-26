package reducer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func runLines(lines []string, kind, cwd, ws string) *Findings {
	p := New(Config{Kind: kind, Cwd: cwd, Workspace: ws})
	for _, l := range lines {
		p.Feed(l)
	}
	return p.Finish()
}

func readTestdata(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestRedactPatterns(t *testing.T) {
	cases := []struct {
		in       string
		mustHave string
		mustNot  string
	}{
		{"Authorization: Bearer abcdef1234567890xyz", "Bearer ***", "abcdef1234567890xyz"},
		{"password=hunter2", "password=***", "hunter2"},
		{`api_key: 'abcd1234'`, "api_key: '***'", "abcd1234"},
		{"token=abcd", "token=***", "abcd"},
		{"use key AKIAIOSFODNN7EXAMPLE now", "AKIA***", "AKIAIOSFODNN7EXAMPLE"},
		{"ghp_1234567890abcdefghijklmnopqrstuv", "gh*_***", "1234567890abcdefghijklmnopqrstuv"},
		{"key sk-1234567890abcdef here", "sk-***", "sk-1234567890abcdef"},
		{"postgres://user:s3cret@db.local/app", "user:***@db.local", "s3cret"},
	}
	for _, c := range cases {
		got, n := Redact(c.in)
		if n == 0 {
			t.Errorf("Redact(%q) made no replacements", c.in)
		}
		if !strings.Contains(got, c.mustHave) {
			t.Errorf("Redact(%q) = %q, want substring %q", c.in, got, c.mustHave)
		}
		if strings.Contains(got, c.mustNot) {
			t.Errorf("Redact(%q) leaked %q in %q", c.in, c.mustNot, got)
		}
		again, n2 := Redact(got)
		if n2 != 0 || again != got {
			t.Errorf("Redact not idempotent for %q: %q -> %q (hits=%d)", c.in, got, again, n2)
		}
	}
	// Benign text must be untouched.
	if got, n := Redact("token budget is 1500 for this command"); n != 0 || got != "token budget is 1500 for this command" {
		t.Errorf("benign text changed: %q (%d)", got, n)
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	in := "\x1b[31mloading 10%\x1b[0m\rloading 100%\x1b[0m"
	a, _ := NormalizeLine(in)
	b, _ := NormalizeLine(a)
	if a != "loading 100%" || a != b {
		t.Fatalf("normalize = %q, twice = %q", a, b)
	}
}

func TestDedupeFolding(t *testing.T) {
	lines := []string{
		"warning: slow retry attempt 1 observed", "warning: slow retry attempt 2 observed", "warning: slow retry attempt 3 observed",
		"unique line of output", "another unique line",
	}
	f := runLines(lines, "text", "", "")
	if f.DupFolded != 2 {
		t.Fatalf("DupFolded = %d, want 2", f.DupFolded)
	}
	if len(f.Dupes) != 1 || f.Dupes[0].Count != 3 || f.Dupes[0].Category != 1 {
		t.Fatalf("unexpected dupes: %+v", f.Dupes)
	}
	if k := DedupeKey("x 1"); k != DedupeKey("x 2") {
		t.Fatalf("keys differ: %q vs %q", k, DedupeKey("x 2"))
	}
	if k := DedupeKey("x 1"); k != DedupeKey(k) {
		t.Fatalf("DedupeKey not idempotent: %q vs %q", k, DedupeKey(k))
	}
}

func TestPytestSample(t *testing.T) {
	f := runLines(readTestdata(t, "pytest_sample.txt"), "pytest", "", "C:/work/demo")
	if f.Tests == nil {
		t.Fatal("no tests section parsed")
	}
	ts := f.Tests
	if ts.Framework != "pytest" {
		t.Errorf("framework = %q", ts.Framework)
	}
	wantSummary := "12 failed, 340 passed, 8 warnings in 91.20s"
	if ts.SummaryLine != wantSummary {
		t.Errorf("summary = %q, want %q", ts.SummaryLine, wantSummary)
	}
	if ts.TotalFailed != 12 || len(ts.Failures) != 12 {
		t.Fatalf("TotalFailed=%d len(Failures)=%d, want 12/12", ts.TotalFailed, len(ts.Failures))
	}
	f0 := ts.Failures[0]
	if f0.File != "tests/test_auth.py" || f0.Line != 45 || f0.Test != "test_login_expired" {
		t.Errorf("failure[0] = %+v", f0)
	}
	if !strings.Contains(f0.Message, "expected 401, got 200") {
		t.Errorf("failure[0].Message = %q", f0.Message)
	}
	for i, fl := range ts.Failures {
		if fl.File == "" || fl.Line == 0 || fl.Test == "" || fl.Message == "" {
			t.Errorf("failure[%d] incomplete: %+v", i, fl)
		}
	}
	if f.DupFolded == 0 {
		t.Error("expected repeated warnings to be folded")
	}
	if f.FirstError == "" || !strings.Contains(f.FirstError, "expected 401") {
		t.Errorf("first error = %q", f.FirstError)
	}
}

func TestJestParsing(t *testing.T) {
	lines := []string{
		"FAIL src/auth.test.js",
		"  ● Authentication › rejects expired token",
		"    expect(received).toBe(expected)",
		"    Expected: 401",
		"    Received: 200",
		"      at Object.<anonymous> (src/auth.test.js:43:24)",
		"  ✕ rejects expired token (12 ms)",
		"  ✓ refreshes token (4 ms)",
		"Tests:       1 failed, 1 passed, 2 total",
		"Test Suites: 1 failed, 1 passed, 2 total",
		"Time:        3.214 s",
	}
	f := runLines(lines, "jest", "", "")
	if f.Tests == nil {
		t.Fatal("no tests section")
	}
	ts := f.Tests
	if ts.TotalFailed != 1 || len(ts.Failures) != 1 {
		t.Fatalf("failures = %+v (total %d)", ts.Failures, ts.TotalFailed)
	}
	fl := ts.Failures[0]
	if fl.Test != "rejects expired token" || fl.File != "src/auth.test.js" || fl.Line != 43 {
		t.Errorf("failure = %+v", fl)
	}
	if !strings.Contains(fl.Message, "Expected: 401") || !strings.Contains(fl.Message, "Received: 200") {
		t.Errorf("message = %q", fl.Message)
	}
	if !strings.HasPrefix(ts.SummaryLine, "Tests:") || !strings.Contains(ts.SummaryLine, "1 failed, 1 passed, 2 total") {
		t.Errorf("summary = %q", ts.SummaryLine)
	}
}

func TestGotestParsing(t *testing.T) {
	lines := []string{
		"=== RUN   TestParseOK",
		"--- PASS: TestParseOK (0.00s)",
		"=== RUN   TestParseError",
		"    parser_test.go:42: expected token ')' but got ']'",
		"--- FAIL: TestParseError (0.00s)",
		"FAIL",
		"FAIL\texample.com/app/parser\t0.023s",
		"ok  \texample.com/app/util\t0.011s",
	}
	f := runLines(lines, "gotest", "", "")
	if f.Tests == nil {
		t.Fatal("no tests section")
	}
	ts := f.Tests
	if ts.TotalFailed != 1 || len(ts.Failures) != 1 {
		t.Fatalf("failures = %+v total=%d", ts.Failures, ts.TotalFailed)
	}
	fl := ts.Failures[0]
	if fl.Test != "TestParseError" || fl.File != "parser_test.go" || fl.Line != 42 {
		t.Errorf("failure = %+v", fl)
	}
	if !strings.Contains(fl.Message, "expected token") {
		t.Errorf("message = %q", fl.Message)
	}
	if ts.SummaryLine != "1 failed, 1 ok packages" {
		t.Errorf("summary = %q", ts.SummaryLine)
	}
}

func TestCargoParsing(t *testing.T) {
	lines := []string{
		"running 2 tests",
		"test tests::parse_ok ... ok",
		"test tests::parse_error ... FAILED",
		"",
		"failures:",
		"",
		"---- tests::parse_error stdout ----",
		"thread 'tests::parse_error' panicked at src/parser.rs:42:9:",
		"expected token ')' but got ']'",
		"note: run with `RUST_BACKTRACE=1` environment variable to display a backtrace",
		"",
		"failures:",
		"    tests::parse_error",
		"",
		"test result: FAILED. 1 passed; 1 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.12s",
	}
	f := runLines(lines, "cargo", "", "")
	if f.Tests == nil {
		t.Fatal("no tests section")
	}
	ts := f.Tests
	if len(ts.Failures) != 1 || ts.TotalFailed != 1 {
		t.Fatalf("failures = %+v total=%d", ts.Failures, ts.TotalFailed)
	}
	fl := ts.Failures[0]
	if fl.Test != "tests::parse_error" || fl.File != "src/parser.rs" || fl.Line != 42 {
		t.Errorf("failure = %+v", fl)
	}
	if !strings.Contains(fl.Message, "expected token") {
		t.Errorf("message = %q", fl.Message)
	}
	if !strings.HasPrefix(ts.SummaryLine, "test result: FAILED. 1 passed; 1 failed") {
		t.Errorf("summary = %q", ts.SummaryLine)
	}
}

func TestDiagnostics(t *testing.T) {
	lines := []string{
		"error[E0308]: mismatched types",
		" --> src/main.rs:12:5",
		"  |",
		"12 |     let x: i32 = \"s\";",
		"  |            ^^^ expected `i32`, found `&str`",
		"  |",
		"  = help: try `x.parse::<i32>()`",
		"",
		"error[E0425]: cannot find value `y` in this scope",
		" --> src/main.rs:20:9",
		"  |",
		"20 |     println!(\"{}\", y);",
		"  |                  ^ not found in this scope",
		"",
		"error[E0308]: mismatched types",
		" --> src/lib.rs:7:1",
		"  |",
		"7 | fn f() -> i32 { \"oops\" }",
		"  |                ^^^^^^ expected `i32`, found `&str`",
		"",
		"src/main.c:12:5: error: 'x' undeclared (first use in this function)",
		"src/app.ts(3,4): error TS2322: Type 'string' is not assignable to type 'number'.",
		"src/types.ts:9:1 - error TS2304: Cannot find name 'Foo'.",
	}
	f := runLines(lines, "cargo", "", "")
	if f.DiagTotal != 6 {
		t.Fatalf("DiagTotal = %d, want 6", f.DiagTotal)
	}
	if len(f.Diags) != 5 {
		t.Fatalf("groups = %d, want 5: %+v", len(f.Diags), f.Diags)
	}
	byFile := map[string]DiagGroup{}
	for _, g := range f.Diags {
		byFile[g.File] = g
	}
	if g := byFile["src/main.rs"]; g.Count != 2 || len(g.Items) != 2 || g.Items[0].Code != "E0308" || g.Items[0].Line != 12 || g.Items[0].Col != 5 {
		t.Errorf("src/main.rs group = %+v", g)
	}
	if g := byFile["src/main.c"]; g.Count != 1 || g.Items[0].Line != 12 {
		t.Errorf("src/main.c group = %+v", g)
	}
	if g := byFile["src/app.ts"]; g.Count != 1 || g.Items[0].Code != "TS2322" {
		t.Errorf("src/app.ts group = %+v", g)
	}
	if g := byFile["src/types.ts"]; g.Count != 1 || g.Items[0].Code != "TS2304" {
		t.Errorf("src/types.ts group = %+v", g)
	}
	// Rust snippet decoration lines must not be counted as duplicates.
	for _, d := range f.Dupes {
		if strings.HasPrefix(strings.TrimSpace(d.Text), "|") || strings.Contains(d.Text, "let x: i32") {
			t.Errorf("snippet line leaked into duplicates: %q", d.Text)
		}
	}
}

func TestDiffSummary(t *testing.T) {
	f := runLines(readTestdata(t, "diff_sample.patch"), "diff", "", "")
	if f.Diffs == nil {
		t.Fatal("no diff section")
	}
	d := f.Diffs
	if d.TotalFiles != 32 {
		t.Errorf("TotalFiles = %d, want 32", d.TotalFiles)
	}
	if len(d.Files) != 32 {
		t.Fatalf("stored files = %d", len(d.Files))
	}
	f0 := d.Files[0]
	if f0.Path != "src/auth/login.go" {
		t.Errorf("first path = %q", f0.Path)
	}
	if f0.Added != 43 || f0.Removed != 25 {
		t.Errorf("first add/remove = +%d -%d, want +43 -25", f0.Added, f0.Removed)
	}
	if len(f0.Hunks) != 1 || !strings.HasPrefix(f0.Hunks[0], "@@ -40,7 +40,9 @@ func (s *Service) Login") {
		t.Errorf("hunks = %v", f0.Hunks)
	}
	// 31 small files: each has a hunk, plus login.go and refund.go
	if d.TotalAdded == 0 || d.TotalRemoved == 0 {
		t.Errorf("totals = +%d -%d", d.TotalAdded, d.TotalRemoved)
	}
}

func TestStackFolding(t *testing.T) {
	lines := []string{"Traceback (most recent call last):"}
	for i := 0; i < 60; i++ {
		p := "/usr/lib/python3.11/site-packages/lib_" + itoa(i) + ".py"
		if i%10 == 0 {
			p = "/repo/app/mod_" + itoa(i) + ".py"
		}
		lines = append(lines, `  File "`+p+`", line `+itoa(100+i)+`, in func_`+itoa(i))
		lines = append(lines, "    return inner()")
	}
	lines = append(lines, "KeyError: 'refund_id'")
	f := runLines(lines, "stack", "/repo", "/repo")
	if len(f.Stacks) != 1 {
		t.Fatalf("stacks = %d", len(f.Stacks))
	}
	sb := f.Stacks[0]
	if sb.TotalFrames != 60 {
		t.Errorf("TotalFrames = %d", sb.TotalFrames)
	}
	// kept: top3 + bottom8 + workspace middle frames i=10,20,30,40,50 (i=0 already in top) = 16
	if len(sb.Frames) != 16 {
		t.Errorf("kept frames = %d, want 16 (%v)", len(sb.Frames), frameTexts(sb))
	}
	if sb.Omitted != 44 {
		t.Errorf("Omitted = %d, want 44", sb.Omitted)
	}
	joined := strings.Join(frameTexts(sb), "\n")
	if !strings.Contains(joined, "mod_30.py") {
		t.Error("workspace frame mod_30.py was not kept")
	}
	if sb.Header != "Traceback (most recent call last):" {
		t.Errorf("header = %q", sb.Header)
	}

	// Two identical tracebacks fold into one block with count 2.
	dup := append(append([]string{}, lines...), lines...)
	f2 := runLines(dup, "stack", "/repo", "/repo")
	if len(f2.Stacks) != 1 || f2.Stacks[0].Count != 2 || f2.StackBlocks != 2 {
		t.Errorf("dedupe blocks: len=%d count=%d blocks=%d", len(f2.Stacks), f2.Stacks[0].Count, f2.StackBlocks)
	}
	if f2.StackOmitted != 88 {
		t.Errorf("StackOmitted = %d, want 88", f2.StackOmitted)
	}
}

func frameTexts(sb StackBlock) []string {
	var out []string
	for _, f := range sb.Frames {
		out = append(out, f.Text)
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestJavaAndNodeStacks(t *testing.T) {
	java := []string{
		"Exception in thread \"main\" java.lang.IllegalStateException: boom",
		"\tat com.example.App.run(App.java:42)",
	}
	for i := 0; i < 30; i++ {
		java = append(java, "\tat com.example.pkg.Deep.call_"+itoa(i)+"(Deep.java:"+itoa(i+1)+")")
	}
	java = append(java, "\tat com.example.App.main(App.java:10)")
	f := runLines(java, "java", "/work", "/work")
	if len(f.Stacks) != 1 {
		t.Fatalf("java stacks = %d", len(f.Stacks))
	}
	sb := f.Stacks[0]
	// 1 header-level frame + 30 Deep frames + 1 App.main frame = 32; kept 3+8 = 11
	if sb.TotalFrames != 32 || sb.Omitted != 21 {
		t.Errorf("java TotalFrames=%d Omitted=%d, want 32/21", sb.TotalFrames, sb.Omitted)
	}
	if f.FirstError == "" || !strings.Contains(f.FirstError, "IllegalStateException") {
		t.Errorf("java first error = %q", f.FirstError)
	}

	node := []string{
		"TypeError: Cannot read properties of undefined (reading 'token')",
		"    at getToken (/work/src/auth.js:12:20)",
		"    at Object.<anonymous> (/work/src/app.js:30:5)",
		"    at Module._compile (node:internal/modules/cjs/loader:1256:14)",
		"    at node:internal/main/run_main_module:23:47",
		"",
	}
	fn := runLines(node, "node", "/work", "/work")
	if len(fn.Stacks) != 1 {
		t.Fatalf("node stacks = %d", len(fn.Stacks))
	}
	if fn.Stacks[0].TotalFrames != 4 {
		t.Errorf("node frames = %d: %v", fn.Stacks[0].TotalFrames, frameTexts(fn.Stacks[0]))
	}
	if fn.FirstError == "" || !strings.Contains(fn.FirstError, "TypeError") {
		t.Errorf("node first error = %q", fn.FirstError)
	}
}

func TestGoStack(t *testing.T) {
	lines := []string{
		"panic: runtime error: index out of range [5] with length 3",
		"",
		"goroutine 1 [running]:",
		"main.process(0xc000010000)",
		"\t/work/app/main.go:42 +0x1d",
		"main.main()",
		"\t/work/app/main.go:12 +0x25",
		"created by main.init in goroutine 1",
		"\t/usr/local/go/src/runtime/proc.go:100 +0x10",
		"",
	}
	f := runLines(lines, "stack", "/work", "/work")
	if len(f.Stacks) != 1 {
		t.Fatalf("go stacks = %d", len(f.Stacks))
	}
	sb := f.Stacks[0]
	if sb.TotalFrames != 3 {
		t.Errorf("go frames = %d: %v", sb.TotalFrames, frameTexts(sb))
	}
	joined := strings.Join(frameTexts(sb), "\n")
	if !strings.Contains(joined, "/work/app/main.go:42") {
		t.Errorf("go path not attached: %v", frameTexts(sb))
	}
	if f.FirstError != "panic: runtime error: index out of range [5] with length 3" {
		t.Errorf("first error = %q", f.FirstError)
	}
}

func TestJSONShape(t *testing.T) {
	lines := []string{
		"{",
		`  "id": 42,`,
		`  "message": "` + strings.Repeat("x", 300) + `",`,
		`  "items": [{"id": 1, "name": "a"}, {"id": 2, "name": "b"}],`,
		`  "nested": {"a": {"b": {"c": {"d": 1}}}},`,
		`  "empty": [],`,
		`  "flag": true`,
		"}",
	}
	f := runLines(lines, "json", "", "")
	if f.JSON == nil {
		t.Fatalf("JSON section missing (invalid=%v)", f.JSONInvalid)
	}
	joined := strings.Join(f.JSON.Lines, "\n")
	for _, want := range []string{
		`message: "` + strings.Repeat("x", 200) + `…" (300 chars)`,
		"items: [2 items] first: {id, name}",
		"nested: {object, 1 keys}",
		"flag: true",
		"id: 42",
		"empty: []",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("JSON shape missing %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, `"d": 1`) {
		t.Errorf("depth limit exceeded:\n%s", joined)
	}

	bad := runLines([]string{`{"broken": `, `123`}, "json", "", "")
	if bad.JSON != nil || !bad.JSONInvalid {
		t.Errorf("invalid JSON: section=%v invalid=%v", bad.JSON, bad.JSONInvalid)
	}
}

func TestInfoLine(t *testing.T) {
	yes := []string{
		"FAILED tests/test_a.py::test_x - AssertionError: boom",
		"tests/test_a.py:45: AssertionError",
		"Src/auth.test.js:12:5 error: x",
		"diff --git a/src/x.go b/src/x.go",
		"@@ -1,3 +1,4 @@ func main()",
		"ERROR: connection refused",
		"    at Object.<anonymous> (src/auth.test.js:43:24)",
		"https://example.com/docs",
	}
	for _, s := range yes {
		if !IsInfoLine(s) {
			t.Errorf("IsInfoLine(%q) = false, want true", s)
		}
	}
	no := []string{"hello world", "    x = 42", "just some ordinary line", ""}
	for _, s := range no {
		if IsInfoLine(s) {
			t.Errorf("IsInfoLine(%q) = true, want false", s)
		}
	}
}

func TestPipelineDeterministic(t *testing.T) {
	lines := readTestdata(t, "pytest_sample.txt")
	a := runLines(lines, "pytest", "", "")
	b := runLines(lines, "pytest", "", "")
	if !reflect.DeepEqual(a, b) {
		t.Fatal("pipeline output is not deterministic")
	}
}
