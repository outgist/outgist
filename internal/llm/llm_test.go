package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/outgist/outgist/internal/config"
)

const testKeyEnv = "OUTGIST_LLM_TEST_KEY"

func testLLM(base string, timeoutSec int) config.LLM {
	return config.LLM{
		Enabled:    true,
		BaseURL:    base,
		Model:      "test-model",
		APIKeyEnv:  testKeyEnv,
		TimeoutSec: timeoutSec,
	}
}

type capturedRequest struct {
	method string
	path   string
	auth   string
	ctype  string
	model  string
	temp   float64
	msgs   []chatMessage
}

func okBody(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	})
	return string(b)
}

func chatHandler(t *testing.T, capture *capturedRequest, status int, body string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if capture != nil {
			b, _ := io.ReadAll(r.Body)
			var req chatRequest
			if err := json.Unmarshal(b, &req); err != nil {
				t.Errorf("request body is not JSON: %v", err)
			}
			*capture = capturedRequest{
				method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"),
				ctype: r.Header.Get("Content-Type"), model: req.Model, temp: req.Temperature, msgs: req.Messages,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestPolishSuccess(t *testing.T) {
	t.Setenv(testKeyEnv, "test-key-123")
	var got capturedRequest
	srv := httptest.NewServer(chatHandler(t, &got, http.StatusOK, okBody("[outgist abc123] polished\nomitted  3 lines\nfull     outgist recall abc123")))
	defer srv.Close()

	digestText := "[outgist abc123] demo   exit 1   1.0 KB / 12 lines -> 120 B  (~88.0% cut)\nomitted  3 lines\nfull     outgist recall abc123 --lines 1-5"
	raw := "raw line one\nraw line two\n"
	out, ok, err := Polish(context.Background(), testLLM(srv.URL+"/v1/", 5), digestText, raw)
	if err != nil || !ok {
		t.Fatalf("Polish() = (%q, %v, %v), want ok", out, ok, err)
	}
	wantOut := "[outgist abc123] polished\nomitted  3 lines\nfull     outgist recall abc123\n"
	if out != wantOut {
		t.Fatalf("out = %q, want %q", out, wantOut)
	}
	if got.method != http.MethodPost || got.path != "/v1/chat/completions" {
		t.Errorf("request = %s %s", got.method, got.path)
	}
	if got.auth != "Bearer test-key-123" {
		t.Errorf("Authorization = %q", got.auth)
	}
	if got.ctype != "application/json" {
		t.Errorf("Content-Type = %q", got.ctype)
	}
	if got.model != "test-model" || got.temp != 0 {
		t.Errorf("model=%q temperature=%v, want test-model / 0", got.model, got.temp)
	}
	if len(got.msgs) != 2 || got.msgs[0].Role != "system" || got.msgs[1].Role != "user" {
		t.Fatalf("messages = %+v", got.msgs)
	}
	if got.msgs[0].Content != systemPrompt {
		t.Errorf("system prompt mismatch")
	}
	u := got.msgs[1].Content
	if !strings.Contains(u, "DIGEST:\n"+digestText) {
		t.Errorf("user message missing raw digest:\n%s", u)
	}
	if !strings.Contains(u, "FIRST RAW LINES") || !strings.HasSuffix(u, raw) {
		t.Errorf("user message missing raw snippet:\n%s", u)
	}
}

func TestPolishStripsCodeFences(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"fenced with language", "```text\nline one\nline two\n```", "line one\nline two\n"},
		{"fenced bare", "```\nline one\n```", "line one\n"},
		{"plain", "plain line", "plain line\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(chatHandler(t, nil, http.StatusOK, okBody(tc.content)))
			defer srv.Close()
			out, ok, err := Polish(context.Background(), testLLM(srv.URL, 5), "digest", "raw")
			if err != nil || !ok {
				t.Fatalf("Polish() = (%q, %v, %v)", out, ok, err)
			}
			if out != tc.want {
				t.Fatalf("out = %q, want %q", out, tc.want)
			}
		})
	}
}

func TestPolishEmptyResponse(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	for _, content := range []string{"   \n  ", "```\n```"} {
		srv := httptest.NewServer(chatHandler(t, nil, http.StatusOK, okBody(content)))
		out, ok, err := Polish(context.Background(), testLLM(srv.URL, 5), "digest", "raw")
		srv.Close()
		if err != nil || ok || out != "" {
			t.Fatalf("content %q: Polish() = (%q, %v, %v), want empty/not-ok/nil", content, out, ok, err)
		}
	}
}

func TestPolishMissingAPIKey(t *testing.T) {
	t.Setenv(testKeyEnv, "")
	_, ok, err := Polish(context.Background(), testLLM("http://127.0.0.1:1", 5), "digest", "raw")
	if err == nil || ok {
		t.Fatalf("Polish() = ok=%v err=%v, want missing-key error", ok, err)
	}
	if !strings.Contains(err.Error(), testKeyEnv) || !strings.Contains(err.Error(), "not set") {
		t.Fatalf("err = %v, want mention of %s not set", err, testKeyEnv)
	}
}

func TestPolishConfigValidation(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()

	_, ok, err := Polish(context.Background(), testLLM("", 5), "d", "r")
	if err == nil || ok || !strings.Contains(err.Error(), "base_url") {
		t.Errorf("empty base_url: ok=%v err=%v", ok, err)
	}
	cfg := testLLM(srv.URL, 5)
	cfg.Model = ""
	_, ok, err = Polish(context.Background(), cfg, "d", "r")
	if err == nil || ok || !strings.Contains(err.Error(), "model") {
		t.Errorf("empty model: ok=%v err=%v", ok, err)
	}
	if calls != 0 {
		t.Errorf("invalid config should not issue requests, got %d", calls)
	}
}

func TestPolishHTTPError(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	srv := httptest.NewServer(chatHandler(t, nil, http.StatusInternalServerError, `{"error":{"message":"mock upstream exploded"}}`))
	defer srv.Close()
	_, ok, err := Polish(context.Background(), testLLM(srv.URL, 5), "d", "r")
	if err == nil || ok {
		t.Fatalf("Polish() = ok=%v err=%v, want HTTP error", ok, err)
	}
	if !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "mock upstream exploded") {
		t.Fatalf("err = %v", err)
	}
}

func TestPolishAPIErrorIn200(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	srv := httptest.NewServer(chatHandler(t, nil, http.StatusOK, `{"error":{"message":"quota exceeded (mock)"}}`))
	defer srv.Close()
	_, ok, err := Polish(context.Background(), testLLM(srv.URL, 5), "d", "r")
	if err == nil || ok || err.Error() != "quota exceeded (mock)" {
		t.Fatalf("Polish() = ok=%v err=%v", ok, err)
	}
}

func TestPolishBadJSONAndNoChoices(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	srv := httptest.NewServer(chatHandler(t, nil, http.StatusOK, "this is not json"))
	_, ok, err := Polish(context.Background(), testLLM(srv.URL, 5), "d", "r")
	srv.Close()
	if err == nil || ok || !strings.Contains(err.Error(), "decode response") {
		t.Errorf("bad json: ok=%v err=%v", ok, err)
	}

	srv = httptest.NewServer(chatHandler(t, nil, http.StatusOK, `{"choices":[]}`))
	_, ok, err = Polish(context.Background(), testLLM(srv.URL, 5), "d", "r")
	srv.Close()
	if err == nil || ok || !strings.Contains(err.Error(), "no choices") {
		t.Errorf("no choices: ok=%v err=%v", ok, err)
	}
}

func TestPolishTimeout(t *testing.T) {
	t.Setenv(testKeyEnv, "k")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	defer close(release)

	start := time.Now()
	_, ok, err := Polish(context.Background(), testLLM(srv.URL, 1), "d", "r")
	elapsed := time.Since(start)
	if err == nil || ok || !strings.Contains(err.Error(), "request failed") {
		t.Fatalf("Polish() = ok=%v err=%v, want request failure", ok, err)
	}
	if elapsed < 900*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("timeout took %v, want ~1s", elapsed)
	}
}
