package digest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/outgist/outgist/internal/reducer"
	"github.com/outgist/outgist/internal/token"
)

func loadFindings(t *testing.T, name, kind string) (*reducer.Findings, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	text := string(b)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	p := reducer.New(reducer.Config{Kind: kind})
	for _, l := range lines {
		p.Feed(l)
	}
	return p.Finish(), text
}

func makeInput(f *reducer.Findings, raw string, exit int, budget int) Input {
	return Input{
		RunID: "7f3a2c", Cmd: "pytest -q", ExitCode: exit, DurationMs: 91200,
		RawBytes: int64(len(raw)), RawLines: strings.Count(raw, "\n"),
		EstRawTokens: token.Estimate(raw), Findings: f, Budget: budget,
	}
}

func TestRenderPytestDigest(t *testing.T) {
	f, raw := loadFindings(t, "pytest_sample.txt", "pytest")
	in := makeInput(f, raw, 1, 1500)
	out := Render(in)
	if len(out.FactsMissing) > 0 {
		t.Fatalf("missing facts: %v\n%s", out.FactsMissing, out.Body)
	}
	for _, want := range []string{
		"[outgist 7f3a2c] pytest -q   exit 1",
		"summary  12 failed, 340 passed, 8 warnings in 91.20s",
		"first_error  ",
		"failures (12 total; 1-12 of 12, format: file:line · test · message)",
		"tests/test_auth.py:45",
		"test_login_expired",
		"AssertionError: expected 401, got 200",
		"omitted  ",
		"duplicate lines folded",
		"outgist recall 7f3a2c --grep \"test_login_expired\"",
		"outgist recall 7f3a2c --lines ",
		"(~", "% cut",
	} {
		if !strings.Contains(out.Body, want) {
			t.Errorf("digest missing %q\n%s", want, out.Body)
		}
	}
	if strings.Contains(out.Body, "\x1b") {
		t.Error("digest contains ANSI escape")
	}
	if out.DigestTokens > 1500 {
		t.Errorf("digest tokens = %d, over budget 1500", out.DigestTokens)
	}
	if out.DigestTokens != token.Estimate(out.Body) || out.DigestBytes != len(out.Body) {
		t.Errorf("metrics mismatch: tok=%d est=%d bytes=%d len=%d", out.DigestTokens, token.Estimate(out.Body), out.DigestBytes, len(out.Body))
	}
	if out.Facts.RunID != "7f3a2c" || out.Facts.ExitCode != 1 || out.Facts.SummaryLine == "" || len(out.Facts.Locations) == 0 || out.Facts.FirstError == "" {
		t.Errorf("facts = %+v", out.Facts)
	}
	if !out.Facts.OmittedMarker || !out.Facts.RecallHintOK {
		t.Errorf("recall/omitted flags = %+v", out.Facts)
	}
	// Determinism.
	again := Render(in)
	if again.Body != out.Body {
		t.Fatal("Render is not deterministic")
	}
}

func TestRenderSmallBudget(t *testing.T) {
	f, raw := loadFindings(t, "pytest_sample.txt", "pytest")
	for _, budget := range []int{300, 500, 800, 1500, 4000} {
		in := makeInput(f, raw, 1, budget)
		out := Render(in)
		if len(out.FactsMissing) > 0 {
			t.Errorf("budget %d: missing facts %v\n%s", budget, out.FactsMissing, out.Body)
		}
		if limit := budget + budget/10; out.DigestTokens > limit {
			t.Errorf("budget %d: digest tokens %d exceed 110%% limit %d", budget, out.DigestTokens, limit)
		}
		if !strings.Contains(out.Body, "omitted  ") || !strings.Contains(out.Body, "outgist recall 7f3a2c") {
			t.Errorf("budget %d: footer/recall missing", budget)
		}
		if !strings.Contains(out.Body, "exit 1") {
			t.Errorf("budget %d: exit code missing", budget)
		}
	}
	// Smaller budget must not produce a larger digest than a bigger one.
	small := Render(makeInput(f, raw, 1, 300))
	big := Render(makeInput(f, raw, 1, 4000))
	if small.DigestTokens > big.DigestTokens {
		t.Errorf("300-token digest (%d) larger than 4000-token digest (%d)", small.DigestTokens, big.DigestTokens)
	}
}

func TestBudgetTrimsFailures(t *testing.T) {
	fails := make([]reducer.Failure, 60)
	for i := range fails {
		fails[i] = reducer.Failure{
			File: fmt.Sprintf("tests/test_module_%02d.py", i), Line: 10 + i,
			Test:    fmt.Sprintf("test_failure_case_%02d", i),
			Message: fmt.Sprintf("AssertionError: expected value %d to equal %d", i, i+1),
			SrcLine: 100 + i,
		}
	}
	f := &reducer.Findings{
		Kind: "pytest", TotalLines: 5000, FirstError: "AssertionError: boom", FirstErrorLine: 120,
		SummaryLine: "60 failed, 0 passed in 1.00s",
		Tests: &reducer.TestSection{
			Framework: "pytest", SummaryLine: "60 failed, 0 passed in 1.00s",
			TotalFailed: 60, Failures: fails,
		},
	}
	raw := strings.Repeat("line\n", 5000)
	out := Render(makeInput(f, raw, 1, 500))
	if len(out.FactsMissing) > 0 {
		t.Fatalf("missing facts: %v\n%s", out.FactsMissing, out.Body)
	}
	if out.ShownFailures <= 0 || out.ShownFailures >= 60 {
		t.Fatalf("ShownFailures = %d, expected a partial list", out.ShownFailures)
	}
	if !strings.Contains(out.Body, "more failures") {
		t.Errorf("missing 'more failures' marker:\n%s", out.Body)
	}
	if out.DigestTokens > 550 {
		t.Errorf("digest tokens %d over 110%% of 500", out.DigestTokens)
	}
	if !strings.Contains(out.Body, "failures (60 total; 1-") {
		t.Errorf("failures header wrong:\n%s", out.Body)
	}

	// With a large budget all 60 failures (capped at 25 displayed) still hide
	// the rest behind the "+N more" line.
	outBig := Render(makeInput(f, raw, 1, 8000))
	if outBig.ShownFailures > 25 || !strings.Contains(outBig.Body, "more failures") {
		t.Errorf("large budget ShownFailures=%d", outBig.ShownFailures)
	}
}

func TestVerifyDetectsMissingFacts(t *testing.T) {
	f, raw := loadFindings(t, "pytest_sample.txt", "pytest")
	out := Render(makeInput(f, raw, 1, 1500))

	cases := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{"exit", func(b string) string { return strings.Replace(b, "exit 1", "exit 9", 1) }, "exit_code"},
		{"omitted", func(b string) string { return strings.Replace(b, "\nomitted  ", "\nremoved  ", 1) }, "omitted_marker"},
		{"recall", func(b string) string { return strings.ReplaceAll(b, "outgist recall 7f3a2c", "outgist fetch 7f3a2c") }, "recall_hint"},
		{"summary", func(b string) string { return strings.Replace(b, "12 failed, 340 passed", "99 failed, 0 passed", 1) }, "summary_line"},
		{"location", func(b string) string { return strings.ReplaceAll(b, "tests/test_auth.py:45", "tests/other.py:1") }, "location"},
	}
	for _, c := range cases {
		missing := Verify(c.mutate(out.Body), out.Facts)
		found := false
		for _, m := range missing {
			if m == c.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: Verify missing = %v, want %q", c.name, missing, c.want)
		}
	}
	if missing := Verify(out.Body, out.Facts); len(missing) != 0 {
		t.Errorf("untouched body failed verification: %v", missing)
	}
}

func TestRedactionInDigest(t *testing.T) {
	f := &reducer.Findings{
		Kind: "pytest", TotalLines: 20, FirstError: "login failed password=hunter2 token=abcd1234", FirstErrorLine: 3,
		SummaryLine: "1 failed, 0 passed in 0.10s",
		Tests: &reducer.TestSection{
			Framework: "pytest", SummaryLine: "1 failed, 0 passed in 0.10s", TotalFailed: 1,
			Failures: []reducer.Failure{{
				File: "tests/test_auth.py", Line: 10, Test: "test_secret",
				Message: "Authorization: Bearer abcdef1234567890xyz", SrcLine: 5,
			}},
		},
	}
	raw := strings.Repeat("x", 20000)
	out := Render(makeInput(f, raw, 1, 1500))
	for _, secret := range []string{"hunter2", "abcdef1234567890xyz", "abcd1234"} {
		if strings.Contains(out.Body, secret) {
			t.Errorf("secret %q leaked into digest:\n%s", secret, out.Body)
		}
	}
	for _, want := range []string{"password=***", "Bearer ***", "token=***"} {
		if !strings.Contains(out.Body, want) {
			t.Errorf("digest missing redacted form %q:\n%s", want, out.Body)
		}
	}
	if out.RedactHits < 3 {
		t.Errorf("RedactHits = %d, want >= 3", out.RedactHits)
	}
	if len(out.FactsMissing) > 0 {
		t.Errorf("missing facts after redaction: %v", out.FactsMissing)
	}
	if strings.Contains(out.Facts.FirstError, "hunter2") {
		t.Errorf("facts leaked secret: %q", out.Facts.FirstError)
	}
}

func TestRenderJSONAndDiff(t *testing.T) {
	fj, rawJSON := loadFindings(t, "json_sample.json", "json")
	oj := Render(makeInput(fj, rawJSON, 0, 1500))
	if len(oj.FactsMissing) > 0 {
		t.Fatalf("json missing facts: %v\n%s", oj.FactsMissing, oj.Body)
	}
	for _, want := range []string{"JSON object · top-level: data, meta", "data: [1200 items] first: {", "meta: {object, 3 keys}", "requestId: \"req-96f1\""} {
		if !strings.Contains(oj.Body, want) {
			t.Errorf("json digest missing %q\n%s", want, oj.Body)
		}
	}

	fd, rawDiff := loadFindings(t, "diff_sample.patch", "diff")
	od := Render(makeInput(fd, rawDiff, 0, 1500))
	if len(od.FactsMissing) > 0 {
		t.Fatalf("diff missing facts: %v\n%s", od.FactsMissing, od.Body)
	}
	for _, want := range []string{"summary  32 files changed, +154 -55", "diff (32 files changed, +154 -55; hunks shown for top 3 files by churn)", "src/auth/login.go  +43 -25", "@@ -40,7 +40,9 @@ func (s *Service) Login"} {
		if !strings.Contains(od.Body, want) {
			t.Errorf("diff digest missing %q\n%s", want, od.Body)
		}
	}
}

func TestRenderTimeoutNoteAndExitCode(t *testing.T) {
	f := &reducer.Findings{Kind: "text", TotalLines: 3}
	in := Input{
		RunID: "99aa11", Cmd: "sleep 100", ExitCode: 124, DurationMs: 500, RawBytes: 4096, RawLines: 3,
		EstRawTokens: 1024, Findings: f, Budget: 1500, Note: "timed out after 500ms; the child process tree was killed",
	}
	out := Render(in)
	if !strings.Contains(out.Body, "exit 124") || !strings.Contains(out.Body, "timed out after 500ms") {
		t.Errorf("timeout digest:\n%s", out.Body)
	}
	if !strings.Contains(out.Body, "first_error  (none detected; exit 124)") {
		t.Errorf("missing no-error marker:\n%s", out.Body)
	}
	if len(out.FactsMissing) > 0 {
		t.Errorf("missing facts: %v", out.FactsMissing)
	}
}

func TestVerifyEmptyFacts(t *testing.T) {
	body := "[outgist abcdef] cmd   exit 0   10 B / 1 lines -> 5 B  (~50.0% cut, ~0 tokens saved)   1ms\n"
	body += "summary  all good\n"
	body += "omitted  0 lines · 0 duplicate lines folded · 0 stack frames · 0 items not shown\n"
	body += "full     outgist recall abcdef --lines 1-1\n"
	f := Facts{RunID: "abcdef", ExitCode: 0, SummaryLine: "all good", DurationMs: 1, RawBytes: 10, RawLines: 1}
	if missing := Verify(body, f); len(missing) != 0 {
		t.Fatalf("unexpected missing: %v", missing)
	}
}
