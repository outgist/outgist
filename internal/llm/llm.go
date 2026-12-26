// Package llm implements the optional, opt-in polish step. The deterministic
// digest is always produced first; an LLM is only asked to rewrite it for
// clarity, and its output is kept only if every must-keep fact still verifies.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/outgist/outgist/internal/config"
)

const systemPrompt = `You are polishing a deterministic terminal-output digest for a coding agent.
Rewrite the digest for clarity and readability ONLY.
Rules:
- Do NOT add any fact that is not in the digest.
- Keep every file path, line number, test name, error message, exit code, run id, byte/line count, percentage, recall command and omission count EXACTLY as given.
- Keep the first header line (starting with "[outgist ") unchanged.
- Keep the "omitted" and "full" footer lines unchanged (you may keep everything else too).
- Keep it compact: never exceed the original length by more than 5%.
- Output only the digest text: no preamble, no explanations, no Markdown code fences.`

type chatRequest struct {
	Model       string        `json:"model"`
	Temperature float64       `json:"temperature"`
	Messages    []chatMessage `json:"messages"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Polish asks an OpenAI-compatible chat completions endpoint to rewrite the
// digest. The API key is read from the environment variable named by
// cfg.APIKeyEnv; it is never logged or stored.
func Polish(ctx context.Context, cfg config.LLM, digestText, rawSnippet string) (string, bool, error) {
	key := os.Getenv(cfg.APIKeyEnv)
	if key == "" {
		return "", false, fmt.Errorf("environment variable %s is not set", cfg.APIKeyEnv)
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		return "", false, errors.New("llm.base_url is empty")
	}
	if cfg.Model == "" {
		return "", false, errors.New("llm.model is empty")
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	reqBody := chatRequest{
		Model:       cfg.Model,
		Temperature: 0,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: "DIGEST:\n" + digestText + "\n\nFIRST RAW LINES (first 200 lines, sanitized and redacted):\n" + rawSnippet},
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", false, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", false, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", false, fmt.Errorf("endpoint returned HTTP %d: %s", resp.StatusCode, msg)
	}
	var cr chatResponse
	if err := json.Unmarshal(body, &cr); err != nil {
		return "", false, fmt.Errorf("decode response: %w", err)
	}
	if cr.Error != nil && cr.Error.Message != "" {
		return "", false, errors.New(cr.Error.Message)
	}
	if len(cr.Choices) == 0 {
		return "", false, errors.New("response contained no choices")
	}
	out := strings.TrimSpace(cr.Choices[0].Message.Content)
	out = stripFences(out)
	if out == "" {
		return "", false, nil
	}
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out, true, nil
}

func stripFences(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	if j := strings.LastIndex(s, "```"); j >= 0 {
		s = s[:j]
	}
	return strings.TrimSpace(s)
}
