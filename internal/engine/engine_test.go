package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/digest"
	"github.com/outgist/outgist/internal/encoding"
	"github.com/outgist/outgist/internal/recall"
	"github.com/outgist/outgist/internal/store"
)

// TestHelperProcess is re-executed as the child command by the tests below.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	mode := os.Getenv("HELPER_MODE")
	switch mode {
	case "small":
		fmt.Fprintln(os.Stdout, "hello from helper")
	case "stderr":
		fmt.Fprintln(os.Stdout, "out line 1")
		fmt.Fprintln(os.Stderr, "err line A")
	case "exit7":
		fmt.Fprintln(os.Stderr, "fatal: boom")
		os.Exit(7)
	case "large":
		for i := 0; i < 800; i++ {
			fmt.Fprintf(os.Stdout, "tests/test_misc.py::test_case_%03d PASSED [ %3d%%]\n", i, i*100/800)
		}
		for i := 0; i < 60; i++ {
			fmt.Fprintf(os.Stdout, "  /src/legacy.py:12: DeprecationWarning: old API used here (call %d)\n", i)
		}
		fmt.Fprintln(os.Stdout, "=================================== FAILURES ===================================")
		fmt.Fprintln(os.Stdout, "_________________________________ test_login_expired __________________________________")
		fmt.Fprintln(os.Stdout, ">       assert resp.status_code == 401")
		fmt.Fprintln(os.Stdout, "E       AssertionError: expected 401, got 200")
		fmt.Fprintln(os.Stdout, "tests/test_auth.py:45: AssertionError")
		fmt.Fprintln(os.Stdout, "=========================== short test summary info ============================")
		fmt.Fprintln(os.Stdout, "FAILED tests/test_auth.py::test_login_expired - AssertionError: expected 401, got 200")
		fmt.Fprintln(os.Stdout, "======================== 1 failed, 800 passed in 12.30s ========================")
		os.Exit(1)
	case "secret":
		for i := 0; i < 900; i++ {
			fmt.Fprintf(os.Stdout, "sync job step %d completed normally\n", i)
		}
		fmt.Fprintln(os.Stdout, "=================================== FAILURES ===================================")
		fmt.Fprintln(os.Stdout, "_________________________________ test_secret __________________________________")
		fmt.Fprintln(os.Stdout, ">       call_api()")
		fmt.Fprintln(os.Stdout, "E       AssertionError: Authorization: Bearer abcdef1234567890xyz rejected; password=hunter2")
		fmt.Fprintln(os.Stdout, "tests/test_secret.py:12: AssertionError")
		fmt.Fprintln(os.Stdout, "=========================== short test summary info ============================")
		fmt.Fprintln(os.Stdout, "FAILED tests/test_secret.py::test_secret - AssertionError: Authorization: Bearer abcdef1234567890xyz rejected; password=hunter2")
		fmt.Fprintln(os.Stdout, "======================== 1 failed, 0 passed in 0.50s ========================")
		os.Exit(1)
	case "gbk":
		raw, _ := encoding.GBKEncode(strings.Repeat("2026-12-26 10:00:00 错误 数据库连接超时，订单处理失败\n", 300))
		_, _ = os.Stdout.Write(raw)
		os.Exit(1)
	case "binary":
		_, _ = os.Stdout.Write([]byte{0x00, 0x01, 0x02, 'a', '\n', 0x00, 0xff, 0xfe})
		os.Exit(0)
	case "sleep":
		fmt.Fprintln(os.Stdout, "start")
		time.Sleep(20 * time.Second)
	case "bigline":
		fmt.Fprintln(os.Stdout, strings.Repeat("x", 50000))
	}
	os.Exit(0)
}

func helperArgs(mode string) ([]string, []string) {
	args := []string{os.Args[0], "-test.run=TestHelperProcess", "--"}
	env := append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "HELPER_MODE="+mode)
	return args, env
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func runMode(t *testing.T, mode string, st *store.Store, mutate func(*Options)) *Result {
	t.Helper()
	args, env := helperArgs(mode)
	opt := Options{Args: args, Env: env, Dir: t.TempDir(), Cfg: config.Default(), Store: st, Stdout: io.Discard, Stderr: io.Discard, Budget: 1500}
	if mutate != nil {
		mutate(&opt)
	}
	return Run(context.Background(), opt)
}

func TestRunSmallPassthrough(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "small", st, nil)
	if res.StartErr != nil {
		t.Fatal(res.StartErr)
	}
	if res.Mode != "passthrough" || res.ExitCode != 0 || res.Truncated {
		t.Fatalf("small run = mode %s exit %d truncated %v", res.Mode, res.ExitCode, res.Truncated)
	}
	if res.Digest != "hello from helper\n" {
		t.Fatalf("passthrough digest = %q", res.Digest)
	}
	if !res.Stored || !res.OriginalStored {
		t.Errorf("stored=%v original=%v, want both true", res.Stored, res.OriginalStored)
	}
	if len(res.RunID) != 6 {
		t.Errorf("run id = %q", res.RunID)
	}
	// Stored run is retrievable.
	r, err := st.GetRun(context.Background(), res.RunID)
	if err != nil || r.Mode != "passthrough" || r.RawBytes == 0 {
		t.Fatalf("stored run = %+v err=%v", r, err)
	}
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID})
	if err != nil || rc.Text != res.Digest {
		t.Fatalf("recall digest = %q err=%v", rc.Text, err)
	}
}

func TestRunLargeDigest(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "large", st, nil)
	if res.StartErr != nil {
		t.Fatal(res.StartErr)
	}
	if res.Mode != "digest" || res.Kind != "pytest" || res.ExitCode != 1 || !res.Truncated {
		t.Fatalf("large run = %+v", res)
	}
	if len(res.FactsMissing) > 0 {
		t.Fatalf("missing facts: %v\n%s", res.FactsMissing, res.Digest)
	}
	for _, want := range []string{"[outgist " + res.RunID + "]", "exit 1", "1 failed, 800 passed in 12.30s", "tests/test_auth.py:45", "test_login_expired", "omitted  ", "outgist recall " + res.RunID} {
		if !strings.Contains(res.Digest, want) {
			t.Errorf("digest missing %q\n%s", want, res.Digest)
		}
	}
	if res.DigestTokens > 1650 {
		t.Errorf("digest tokens %d > 1650", res.DigestTokens)
	}
	if res.EstRawTokens <= 1500 {
		t.Errorf("helper output unexpectedly small: %d tokens", res.EstRawTokens)
	}
	if !res.OriginalStored {
		t.Error("original output not stored")
	}
	if len(res.Warnings) > 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}

	// Recall from the stored original.
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, Grep: "expected 401", Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if rc.TotalMatches < 1 || !strings.Contains(rc.Text, "tests/test_auth.py:45") {
		t.Fatalf("recall grep = %+v\n%s", rc, rc.Text)
	}
	// The pipeline line number in the digest hint must be usable.
	lines, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, StartLine: 800, EndLine: 803})
	if err != nil || len(lines.Matches) == 0 {
		t.Fatalf("recall lines = %+v err=%v", lines, err)
	}
	// DB record.
	r, _ := st.GetRun(context.Background(), res.RunID)
	if r.Mode != "digest" || r.Kind != "pytest" || r.ExitCode != 1 || r.DigestTokens != res.DigestTokens || r.ReducerStats == "" {
		t.Errorf("stored run row = %+v", r)
	}
	_ = r
	if r.Ratio() <= 0.5 {
		t.Errorf("expected big cut ratio, got %v", r.Ratio())
	}
}

func TestRunExitCodeAndStderr(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "exit7", st, nil)
	if res.ExitCode != 7 || res.StartErr != nil {
		t.Fatalf("exit7 result = exit %d err %v", res.ExitCode, res.StartErr)
	}
	if ExitCodeForProcess(res.ExitCode) != 7 {
		t.Errorf("process exit code = %d", ExitCodeForProcess(res.ExitCode))
	}
	if res.Mode != "passthrough" || !strings.Contains(res.Digest, "[stderr] fatal: boom") {
		t.Fatalf("stderr tag missing: mode=%s digest=%q", res.Mode, res.Digest)
	}
	// Signals map to 128+N.
	if got := ExitCodeForProcess(-9); got != 137 {
		t.Errorf("ExitCodeForProcess(-9) = %d, want 137", got)
	}
}

func TestRunTimeoutForcesDigest(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "sleep", st, func(o *Options) { o.Timeout = 400 * time.Millisecond })
	if res.StartErr != nil {
		t.Fatal(res.StartErr)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("timeout result: timedOut=%v exit=%d", res.TimedOut, res.ExitCode)
	}
	if res.Mode != "digest" {
		t.Fatalf("timeout mode = %s, want digest", res.Mode)
	}
	for _, want := range []string{"exit 124", "timed out after 400ms", "note  "} {
		if !strings.Contains(res.Digest, want) {
			t.Errorf("timeout digest missing %q:\n%s", want, res.Digest)
		}
	}
	if len(res.FactsMissing) > 0 {
		t.Errorf("missing facts: %v", res.FactsMissing)
	}
}

func TestRunGBKDecoding(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "gbk", st, nil)
	if res.StartErr != nil {
		t.Fatal(res.StartErr)
	}
	if res.ExitCode != 1 || res.Kind != "log" || res.Mode != "digest" {
		t.Fatalf("gbk run = mode %s kind %s exit %d", res.Mode, res.Kind, res.ExitCode)
	}
	if !utf8.ValidString(res.Digest) || strings.Contains(res.Digest, "\ufffd") {
		t.Fatalf("digest is not clean UTF-8:\n%s", res.Digest)
	}
	if !strings.Contains(res.Digest, "数据库连接超时") || !strings.Contains(res.Facts.FirstError, "数据库连接超时") {
		t.Fatalf("Chinese text missing:\n%s", res.Digest)
	}
	// Recall returns decoded UTF-8 as well.
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, Grep: "订单处理失败", MaxBytes: 2048})
	if err != nil {
		t.Fatal(err)
	}
	if rc.TotalMatches == 0 || !strings.Contains(rc.Text, "订单处理失败") {
		t.Fatalf("GBK recall failed:\n%s", rc.Text)
	}
}

func TestRunNoStoreAndForceRaw(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "large", st, func(o *Options) { o.NoStore = true })
	if res.Mode != "digest" || !res.Stored {
		t.Fatalf("no-store result: mode=%s stored=%v", res.Mode, res.Stored)
	}
	if res.OriginalStored {
		t.Fatal("no-store run stored original output")
	}
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, Grep: "test_login_expired"})
	if err != nil {
		t.Fatal(err)
	}
	if !rc.Unavailable || !strings.Contains(rc.Text, "not stored") {
		t.Fatalf("recall on no-store run = %+v", rc)
	}
	// Digest view still works.
	rc, err = recall.Recall(context.Background(), st, recall.Options{ID: res.RunID})
	if err != nil || rc.Text != res.Digest {
		t.Fatalf("digest view for no-store run failed: %v", err)
	}

	// ForceRaw returns the complete output but still stores the original.
	raw := runMode(t, "large", st, func(o *Options) { o.ForceRaw = true })
	if raw.Mode != "raw" || raw.Truncated {
		t.Fatalf("force raw: mode=%s truncated=%v", raw.Mode, raw.Truncated)
	}
	if !strings.Contains(raw.Digest, "test_case_799") || !strings.Contains(raw.Digest, "test_login_expired") {
		t.Errorf("raw output incomplete (%d bytes)", len(raw.Digest))
	}
	if !raw.OriginalStored {
		t.Error("force raw did not store original")
	}
}

func TestRunBinaryPassthrough(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "binary", st, nil)
	want := string([]byte{0x00, 0x01, 0x02, 'a', '\n', 0x00, 0xff, 0xfe})
	if res.Mode != "raw" || !res.Binary || res.Digest != want || res.Kind != "binary" {
		t.Fatalf("binary run: mode=%s binary=%v kind=%s digest=%v", res.Mode, res.Binary, res.Kind, []byte(res.Digest))
	}
	if res.OriginalStored {
		t.Error("binary original should not be stored")
	}
}

func TestRunRawModeAndNilStore(t *testing.T) {
	args, env := helperArgs("small")
	var buf bytes.Buffer
	opt := Options{Args: args, Env: env, Dir: t.TempDir(), Cfg: config.Default(), Raw: true, Stdout: &buf, Stderr: io.Discard, RawStdin: nil}
	res := Run(context.Background(), opt)
	if res.Mode != "raw" || res.ExitCode != 0 || res.Digest != "" {
		t.Fatalf("raw mode result = %+v", res)
	}
	if buf.String() != "hello from helper\n" {
		t.Fatalf("raw stdout = %q", buf.String())
	}

	// No store: still produces a digest, just not persisted.
	res2 := runMode(t, "large", nil, nil)
	if res2.Mode != "digest" || res2.Stored || len(res2.FactsMissing) > 0 {
		t.Fatalf("nil-store run = %+v", res2)
	}
}

func TestRunSecretRedactedInDigestOnly(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "secret", st, nil)
	if res.Mode != "digest" {
		t.Fatalf("mode = %s\n%s", res.Mode, res.Digest)
	}
	for _, secret := range []string{"abcdef1234567890xyz", "hunter2"} {
		if strings.Contains(res.Digest, secret) {
			t.Errorf("secret %q leaked into digest:\n%s", secret, res.Digest)
		}
	}
	if !strings.Contains(res.Digest, "Bearer ***") || !strings.Contains(res.Digest, "password=***") {
		t.Errorf("redacted forms missing:\n%s", res.Digest)
	}
	if len(res.FactsMissing) > 0 {
		t.Errorf("missing facts: %v", res.FactsMissing)
	}
	// The original output must still be recoverable via recall.
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, Grep: "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if rc.TotalMatches == 0 {
		t.Errorf("original output was not preserved: %+v", rc)
	}
	// Every rendered digest verifies against its own facts.
	if m := digest.Verify(res.Digest, res.Facts); len(m) != 0 {
		t.Errorf("facts verify: %v", m)
	}
}

func TestRunBigSingleLine(t *testing.T) {
	st := newStore(t)
	res := runMode(t, "bigline", st, nil)
	if res.StartErr != nil || res.ExitCode != 0 {
		t.Fatalf("bigline failed: exit=%d err=%v", res.ExitCode, res.StartErr)
	}
	// 50k chars = 12.5k tokens > 750, so it is a digest; the line is capped at 2000 runes.
	if res.Mode != "digest" || !strings.Contains(res.Digest, "long lines truncated") {
		t.Fatalf("bigline mode=%s\n%s", res.Mode, res.Digest)
	}
	// The original long line stays in the store; recall clips a single line at
	// 8000 runes (with a visible marker) to bound memory and output size.
	rc, err := recall.Recall(context.Background(), st, recall.Options{ID: res.RunID, StartLine: 1, EndLine: 1, MaxBytes: 200000})
	if err != nil || len(rc.Matches) != 1 || len(rc.Matches[0].Text) != 8000+len(" …[line clipped]") || !strings.Contains(rc.Matches[0].Text, "line clipped") {
		t.Fatalf("recall of long line: matches=%d textlen=%d err=%v", len(rc.Matches), func() int {
			if len(rc.Matches) > 0 {
				return len(rc.Matches[0].Text)
			}
			return -1
		}(), err)
	}
	if len(res.Digest) > 10000 {
		t.Errorf("digest unexpectedly large: %d bytes", len(res.Digest))
	}
	if res.RawLines != 1 {
		t.Errorf("raw lines = %d", res.RawLines)
	}
}

// ---- optional LLM polish (--llm) ----

type llmMock struct {
	calls   atomic.Int32
	mu      sync.Mutex
	auth    string
	model   string
	userMsg string
}

func (m *llmMock) snapshot() (auth, model, userMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.auth, m.model, m.userMsg
}

func extractDigestFromPrompt(user string) string {
	s := user
	if i := strings.Index(s, "DIGEST:\n"); i >= 0 {
		s = s[i+len("DIGEST:\n"):]
	}
	if j := strings.Index(s, "\n\nFIRST RAW LINES"); j >= 0 {
		s = s[:j]
	}
	return s
}

func startLLMMock(t *testing.T, state *llmMock, mode string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.calls.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("llm mock: read body: %v", err)
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			t.Errorf("llm mock: bad request JSON: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		user := ""
		if len(req.Messages) > 1 {
			user = req.Messages[1].Content
		}
		state.mu.Lock()
		state.auth = r.Header.Get("Authorization")
		state.model = req.Model
		state.userMsg = user
		state.mu.Unlock()

		content := ""
		switch mode {
		case "echo":
			content = extractDigestFromPrompt(user)
		case "drop-fact":
			content = "[outgist deadbeef] polished summary that dropped every fact"
		case "http-error":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream down"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": content}}},
		})
	}))
}

func withLLM(baseURL, model string) func(*Options) {
	return func(o *Options) {
		o.UseLLM = true
		o.Cfg.LLM = config.LLM{
			Enabled: true, BaseURL: baseURL, Model: model,
			APIKeyEnv: "OUTGIST_LLM_TEST_KEY", TimeoutSec: 5,
		}
	}
}

func TestRunLLMPolishAccepted(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "sk-llm-test")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "echo")
	defer srv.Close()

	res := runMode(t, "secret", st, withLLM(srv.URL+"/v1", "llm-echo"))
	if res.StartErr != nil {
		t.Fatal(res.StartErr)
	}
	if res.Mode != "llm" {
		t.Fatalf("mode = %s, want llm (warnings=%v)\n%s", res.Mode, res.Warnings, res.Digest)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want child exit code 1 preserved", res.ExitCode)
	}
	if res.ReducerStats["llm_used"] != 1 || res.ReducerStats["llm_fallback"] != 0 {
		t.Errorf("llm stats = %v, want llm_used=1 llm_fallback=0", res.ReducerStats)
	}
	if m := digest.Verify(res.Digest, res.Facts); len(m) != 0 {
		t.Errorf("polished digest failed fact verification: %v", m)
	}
	if !strings.HasPrefix(res.Digest, "[outgist "+res.RunID+"]") {
		t.Errorf("digest header changed:\n%s", res.Digest)
	}
	if len(res.FactsMissing) != 0 {
		t.Errorf("facts missing on accepted run: %v", res.FactsMissing)
	}
	row, err := st.GetRun(context.Background(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Mode != "llm" {
		t.Errorf("stored mode = %q, want llm", row.Mode)
	}
	if body, _, err := st.GetDigest(context.Background(), res.RunID); err != nil || body != res.Digest {
		t.Errorf("stored digest mismatch: err=%v equal=%v", err, body == res.Digest)
	}

	if state.calls.Load() != 1 {
		t.Errorf("llm calls = %d, want 1", state.calls.Load())
	}
	auth, model, userMsg := state.snapshot()
	if auth != "Bearer sk-llm-test" {
		t.Errorf("Authorization = %q", auth)
	}
	if model != "llm-echo" {
		t.Errorf("model = %q", model)
	}
	if !strings.Contains(userMsg, "FIRST RAW LINES") || !strings.Contains(userMsg, "DIGEST:\n[outgist "+res.RunID+"]") {
		t.Errorf("prompt missing digest or raw snippet:\n%s", userMsg)
	}
	// The raw snippet sent to the LLM must already be redacted.
	for _, secret := range []string{"abcdef1234567890xyz", "hunter2"} {
		if strings.Contains(userMsg, secret) {
			t.Errorf("raw secret %q leaked to the LLM:\n%s", secret, userMsg)
		}
	}
	if !strings.Contains(userMsg, "Bearer ***") || !strings.Contains(userMsg, "password=***") {
		t.Errorf("redacted markers missing from LLM prompt:\n%s", userMsg)
	}
}

func TestRunLLMPolishDropsFacts(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "sk-llm-test")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "drop-fact")
	defer srv.Close()

	res := runMode(t, "large", st, withLLM(srv.URL+"/v1", "drop-facts"))
	if res.Mode != "digest" {
		t.Fatalf("mode = %s, want deterministic digest fallback\n%s", res.Mode, res.Digest)
	}
	if res.ReducerStats["llm_fallback"] != 1 || res.ReducerStats["llm_used"] != 0 {
		t.Errorf("llm stats = %v, want llm_fallback=1 llm_used=0", res.ReducerStats)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "facts were missing") {
		t.Errorf("warnings = %v, want fact-check fallback warning", res.Warnings)
	}
	if !strings.HasPrefix(res.Digest, "[outgist "+res.RunID+"]") {
		t.Errorf("fallback digest is not the deterministic one:\n%s", res.Digest)
	}
	if m := digest.Verify(res.Digest, res.Facts); len(m) != 0 {
		t.Errorf("fallback digest failed fact verification: %v", m)
	}
	if row, err := st.GetRun(context.Background(), res.RunID); err != nil || row.Mode != "digest" {
		t.Errorf("stored mode = %q err=%v, want digest", row.Mode, err)
	}
}

func TestRunLLMPolishEndpointError(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "sk-llm-test")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "http-error")
	defer srv.Close()

	res := runMode(t, "large", st, withLLM(srv.URL+"/v1", "broken"))
	if res.Mode != "digest" || res.ReducerStats["llm_fallback"] != 1 {
		t.Fatalf("mode=%s stats=%v, want digest fallback", res.Mode, res.ReducerStats)
	}
	if joined := strings.Join(res.Warnings, "\n"); !strings.Contains(joined, "HTTP 502") || !strings.Contains(joined, "upstream down") {
		t.Errorf("warnings = %v, want HTTP 502 detail", res.Warnings)
	}
	if strings.Contains(res.Digest, "deadbeef") || !strings.HasPrefix(res.Digest, "[outgist "+res.RunID+"]") {
		t.Errorf("digest is not deterministic:\n%s", res.Digest)
	}
}

func TestRunLLMDisabledSkipsRequest(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "sk-llm-test")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "echo")
	defer srv.Close()

	res := runMode(t, "large", st, func(o *Options) {
		o.UseLLM = true
		o.Cfg.LLM = config.LLM{
			Enabled: false, BaseURL: srv.URL + "/v1", Model: "m",
			APIKeyEnv: "OUTGIST_LLM_TEST_KEY", TimeoutSec: 5,
		}
	})
	if res.Mode != "digest" || res.ReducerStats["llm_fallback"] != 1 {
		t.Fatalf("mode=%s stats=%v, want digest fallback", res.Mode, res.ReducerStats)
	}
	if joined := strings.Join(res.Warnings, "\n"); !strings.Contains(joined, "llm.enabled is false") {
		t.Errorf("warnings = %v, want disabled-config warning", res.Warnings)
	}
	if state.calls.Load() != 0 {
		t.Errorf("llm endpoint called %d times while disabled", state.calls.Load())
	}
}

func TestRunLLMWithoutAPIKeySkipsRequest(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "echo")
	defer srv.Close()

	res := runMode(t, "large", st, withLLM(srv.URL+"/v1", "m"))
	if res.Mode != "digest" || res.ReducerStats["llm_fallback"] != 1 {
		t.Fatalf("mode=%s stats=%v, want digest fallback", res.Mode, res.ReducerStats)
	}
	if joined := strings.Join(res.Warnings, "\n"); !strings.Contains(joined, "OUTGIST_LLM_TEST_KEY is not set") {
		t.Errorf("warnings = %v, want missing-key warning", res.Warnings)
	}
	if state.calls.Load() != 0 {
		t.Errorf("llm endpoint called %d times without an API key", state.calls.Load())
	}
}

func TestRunLLMNotCalledWithoutFlag(t *testing.T) {
	t.Setenv("OUTGIST_LLM_TEST_KEY", "sk-llm-test")
	st := newStore(t)
	var state llmMock
	srv := startLLMMock(t, &state, "echo")
	defer srv.Close()

	res := runMode(t, "large", st, func(o *Options) {
		o.Cfg.LLM = config.LLM{
			Enabled: true, BaseURL: srv.URL + "/v1", Model: "m",
			APIKeyEnv: "OUTGIST_LLM_TEST_KEY", TimeoutSec: 5,
		}
	})
	if res.Mode != "digest" || len(res.Warnings) != 0 {
		t.Fatalf("mode=%s warnings=%v, want plain digest", res.Mode, res.Warnings)
	}
	if state.calls.Load() != 0 {
		t.Errorf("llm endpoint called %d times without --llm", state.calls.Load())
	}
}
