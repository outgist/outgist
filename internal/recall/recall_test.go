package recall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/outgist/outgist/internal/store"
)

type fixture struct {
	st      *store.Store
	id      string
	lines   []string
	noStore string // a run with digest but no blobs
}

func buildFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()

	lines := make([]string, 300)
	for i := range lines {
		lines[i] = fmt.Sprintf("filler line %03d", i+1)
	}
	lines[0] = "2026-12-26 10:00:00 INFO start"
	lines[99] = "ERROR database connection refused for order 42"
	lines[100] = "context after error"
	lines[101] = "another context line"
	lines[149] = "plain line with magic_token_xyz not indexed"
	lines[150] = "context after magic"
	lines[199] = "FAILED tests/test_order.py::test_refund - AssertionError: refund_id missing"
	lines[200] = "tests/test_order.py:112: AssertionError"
	lines[249] = "ERROR retry 1"
	lines[250] = "ERROR retry 2"
	lines[251] = "ERROR retry 3"
	data := strings.Join(lines, "\n") + "\n"

	const id = "abc123"
	if err := st.CreateRun(ctx, store.Run{ID: id, TS: 1, Cmd: "demo"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.WriteBlobs(ctx, id, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDigest(ctx, id, "DIGEST-BODY for abc123\n", "{}"); err != nil {
		t.Fatal(err)
	}
	if st.HasFTS() {
		var info []store.InfoLine
		for _, n := range []int{1, 100, 200, 201, 250, 251, 252} {
			info = append(info, store.InfoLine{LineNo: n, Text: lines[n-1]})
		}
		if err := st.InsertInfoLines(ctx, id, info); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.FinishRun(ctx, id, store.RunUpdate{ExitCode: 1, Mode: "digest", Kind: "log", RawBytes: int64(len(data)), RawLines: int64(len(lines)), DigestBytes: 23, EstRawTokens: 900, DigestTokens: 6}); err != nil {
		t.Fatal(err)
	}

	const noStoreID = "def456"
	if err := st.CreateRun(ctx, store.Run{ID: noStoreID, TS: 2, Cmd: "demo2"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDigest(ctx, noStoreID, "ONLY-DIGEST\n", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRun(ctx, noStoreID, store.RunUpdate{ExitCode: 0, Mode: "digest", Kind: "text", RawBytes: 5000, DigestBytes: 12, EstRawTokens: 1200, DigestTokens: 3}); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, id: id, lines: lines, noStore: noStoreID}
}

func TestRecallDigestView(t *testing.T) {
	fx := buildFixture(t)
	res, err := Recall(context.Background(), fx.st, Options{ID: fx.id})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "digest" || res.Text != "DIGEST-BODY for abc123\n" {
		t.Fatalf("digest view = %+v", res)
	}
}

func TestRecallLinesRangeAndPagination(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.id, StartLine: 100, EndLine: 102})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "lines" || len(res.Matches) != 3 || res.Truncated {
		t.Fatalf("lines res = %+v", res)
	}
	if !strings.HasPrefix(res.Text, "[outgist recall @ lines 100-102]") {
		t.Errorf("header = %q", strings.SplitN(res.Text, "\n", 2)[0])
	}
	if !strings.Contains(res.Text, "100 | ERROR database connection refused for order 42") {
		t.Errorf("missing numbered line:\n%s", res.Text)
	}
	if res.Matches[1].Line != 101 || res.Matches[1].Text != "context after error" {
		t.Errorf("matches[1] = %+v", res.Matches[1])
	}

	// --after-line skips ahead.
	res, _ = Recall(ctx, fx.st, Options{ID: fx.id, StartLine: 100, EndLine: 110, AfterLine: 105})
	if len(res.Matches) == 0 || res.Matches[0].Line != 106 {
		t.Fatalf("after-line start = %+v", res.Matches)
	}
	if !strings.HasPrefix(res.Text, "[outgist recall @ lines 106-110]") {
		t.Errorf("header = %q", strings.SplitN(res.Text, "\n", 2)[0])
	}

	// Open-ended "A" range is capped by MaxBytes and reports where to continue.
	res, err = Recall(ctx, fx.st, Options{ID: fx.id, StartLine: 120, EndLine: 130, MaxBytes: 30})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.NextAfterLine != 120 {
		t.Fatalf("tiny budget res = %+v", res)
	}
	if !strings.Contains(res.Text, "continue: outgist recall abc123 --lines 121-130") {
		t.Errorf("missing pagination hint:\n%s", res.Text)
	}
}

func TestRecallGrepFTSWithContext(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: "connection refused", Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "grep" || res.TotalMatches != 1 || len(res.Matches) != 1 {
		t.Fatalf("grep res = %+v", res)
	}
	if res.Matches[0].Line != 100 {
		t.Errorf("match line = %d, want 100", res.Matches[0].Line)
	}
	for _, want := range []string{"99 | filler line 099", "100 | ERROR database connection refused for order 42", "101 | context after error"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("missing context %q in:\n%s", want, res.Text)
		}
	}
	if !strings.HasPrefix(res.Text, "[outgist recall @ lines 99-101]") {
		t.Errorf("header = %q", strings.SplitN(res.Text, "\n", 2)[0])
	}

	// Case-insensitive.
	res, err = Recall(ctx, fx.st, Options{ID: fx.id, Grep: "CONNECTION REFUSED"})
	if err != nil || len(res.Matches) != 1 {
		t.Fatalf("case-insensitive grep = %+v err=%v", res, err)
	}
}

func TestRecallGrepScanFallbackForNonIndexedText(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: "magic_token_xyz", Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalMatches != 1 || len(res.Matches) != 1 || res.Matches[0].Line != 150 {
		t.Fatalf("fallback grep = %+v", res)
	}
	for _, want := range []string{"149 | filler line 149", "150 | plain line with magic_token_xyz not indexed", "151 | context after magic"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("missing %q in:\n%s", want, res.Text)
		}
	}
}

func TestRecallRegexAndNoMatch(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: `ERROR retry [23]`, Regex: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 2 || res.Matches[0].Line != 251 || res.Matches[1].Line != 252 {
		t.Fatalf("regex matches = %+v", res.Matches)
	}
	// Invalid regex is a user error.
	if _, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: `(`, Regex: true}); err == nil {
		t.Fatal("expected invalid regex error")
	}

	res, err = Recall(ctx, fx.st, Options{ID: fx.id, Grep: "definitely_not_present_anywhere"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Note != "no matches" || !strings.Contains(res.Text, "0 matches") || len(res.Matches) != 0 {
		t.Fatalf("no-match res = %+v", res)
	}
	if !strings.Contains(res.Text, "searched 300 lines") {
		t.Errorf("expected searched line count:\n%s", res.Text)
	}
}

func TestRecallGrepMaxBytesPagination(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: "ERROR retry", MaxBytes: 45})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.NextAfterLine == 0 {
		t.Fatalf("expected truncation: %+v", res)
	}
	if res.NextAfterLine != 251 {
		t.Fatalf("next after = %d, want 251\n%s", res.NextAfterLine, res.Text)
	}
	if !strings.Contains(res.Text, "continue: outgist recall abc123 --grep \"ERROR retry\" --after-line 251") {
		t.Errorf("missing continuation hint:\n%s", res.Text)
	}
	// Second page continues after the last included line.
	res2, err := Recall(ctx, fx.st, Options{ID: fx.id, Grep: "ERROR retry", MaxBytes: 45, AfterLine: res.NextAfterLine})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Truncated || len(res2.Matches) != 1 || res2.Matches[0].Line != 252 {
		t.Fatalf("second page = %+v\n%s", res2, res2.Text)
	}
}

func TestRecallUnavailableAndNotFound(t *testing.T) {
	fx := buildFixture(t)
	ctx := context.Background()
	res, err := Recall(ctx, fx.st, Options{ID: fx.noStore, Grep: "anything"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "unavailable" || !res.Unavailable || !strings.Contains(res.Text, "not stored") || !strings.Contains(res.Text, "ONLY-DIGEST") {
		t.Fatalf("unavailable res = %+v", res)
	}
	// Summary view still works without blobs.
	res, err = Recall(ctx, fx.st, Options{ID: fx.noStore})
	if err != nil || res.Mode != "digest" || res.Text != "ONLY-DIGEST\n" {
		t.Fatalf("digest view for no-store run = %+v err=%v", res, err)
	}
	if _, err := Recall(ctx, fx.st, Options{ID: "ffffff"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing run err = %v", err)
	}
}
