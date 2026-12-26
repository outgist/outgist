package stats

import (
	"strings"
	"testing"

	"github.com/outgist/outgist/internal/store"
)

func TestAggregate(t *testing.T) {
	runs := []store.Run{
		{ID: "a", Mode: "digest", Kind: "pytest", RawBytes: 1000, DigestBytes: 100, EstRawTokens: 250, DigestTokens: 25},
		{ID: "b", Mode: "llm", Kind: "gotest", RawBytes: 2000, DigestBytes: 200, EstRawTokens: 500, DigestTokens: 50},
		{ID: "c", Mode: "passthrough", Kind: "text", RawBytes: 50, DigestBytes: 50, EstRawTokens: 12, DigestTokens: 12},
		{ID: "d", Mode: "raw", Kind: "binary", RawBytes: 10, DigestBytes: 10, EstRawTokens: 3, DigestTokens: 3},
		{ID: "e", Mode: "error", Kind: "error"},
	}
	s := Aggregate(runs)
	if s.Runs != 4 || s.DigestRuns != 2 || s.PassThroughRuns != 1 || s.RawRuns != 1 || s.ErrorRuns != 1 {
		t.Fatalf("counts = %+v", s)
	}
	if s.SavedBytes != 2700 {
		t.Errorf("SavedBytes = %d, want 2700", s.SavedBytes)
	}
	if s.SavedTokens != 675 {
		t.Errorf("SavedTokens = %d, want 675", s.SavedTokens)
	}
	if s.MedianCut < 0.8999 || s.MedianCut > 0.9001 {
		t.Errorf("MedianCut = %v, want 0.9", s.MedianCut)
	}
	if s.P95DigestToken != 50 || s.MedianDigestToken != 50 {
		t.Errorf("token percentiles = p50 %d p95 %d", s.MedianDigestToken, s.P95DigestToken)
	}
	if s.Kinds["pytest"] != 1 || s.Kinds["gotest"] != 1 || s.Kinds["text"] != 1 {
		t.Errorf("kinds = %v", s.Kinds)
	}

	md := RenderMarkdown(s, "test")
	for _, want := range []string{
		"| runs | 4 (digest 2 · passthrough 1 · raw 1) |",
		"| saved bytes (digest runs) |",
		"90.0%",
		"| median byte cut (digest runs) | 90.0% |",
		"| digest tokens p50 / p95 | 50 / 50 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}
	txt := RenderText(s, "last 7d")
	for _, want := range []string{"outgist stats  (last 7d)", "runs           4", "median cut     90.0%", "kinds"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text missing %q:\n%s", want, txt)
		}
	}

	empty := Aggregate(nil)
	if empty.Runs != 0 || empty.MedianCut != 0 || empty.P95DigestToken != 0 {
		t.Errorf("empty aggregate = %+v", empty)
	}
	if out := RenderText(empty, "all runs"); !strings.Contains(out, "runs           0") {
		t.Errorf("empty text = %q", out)
	}
}
