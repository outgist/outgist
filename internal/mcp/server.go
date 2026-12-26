// Package mcp implements the Model Context Protocol over stdio using
// newline-delimited JSON-RPC 2.0. Three tools are exposed: run, recall and
// list_runs. Protocol output is the only thing ever written to Out.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/engine"
	"github.com/outgist/outgist/internal/recall"
	"github.com/outgist/outgist/internal/store"
)

// Options configures the server.
type Options struct {
	Store   *store.Store
	Cfg     config.Config
	Version string
	In      io.Reader
	Out     io.Writer
	Log     io.Writer
	Cwd     string
}

type server struct {
	opt Options
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolResult struct {
	Content           []contentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func errResp(code int, id json.RawMessage, msg string) rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func okResp(id json.RawMessage, result any) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func toolError(msg string) toolResult {
	return toolResult{Content: []contentBlock{{Type: "text", Text: msg}}, IsError: true}
}

// Serve runs the stdio server loop until In reaches EOF or ctx is cancelled.
func Serve(ctx context.Context, opt Options) error {
	if opt.In == nil || opt.Out == nil {
		return errors.New("mcp: In and Out are required")
	}
	if opt.Log == nil {
		opt.Log = io.Discard
	}
	s := &server{opt: opt}
	br := bufio.NewReaderSize(opt.In, 1024*1024)
	enc := json.NewEncoder(opt.Out)
	enc.SetEscapeHTML(false)

	write := func(resp rpcResponse) {
		if err := enc.Encode(resp); err != nil {
			fmt.Fprintf(opt.Log, "outgist mcp: write error: %v\n", err)
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			line = []byte(strings.TrimSpace(string(line)))
			if len(line) > 0 {
				s.handleLine(ctx, line, write)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

func (s *server) handleLine(ctx context.Context, line []byte, write func(rpcResponse)) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		write(errResp(-32700, nil, "parse error: "+err.Error()))
		return
	}
	// Responses to server-initiated requests (we send none) are ignored.
	if req.Method == "" {
		return
	}
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if isNotification {
		// notifications/initialized, notifications/cancelled, ... need no reply.
		return
	}
	switch req.Method {
	case "initialize":
		res := s.handleInitialize(req.Params)
		write(okResp(req.ID, res))
	case "ping":
		write(okResp(req.ID, map[string]any{}))
	case "tools/list":
		write(okResp(req.ID, map[string]any{"tools": s.tools()}))
	case "tools/call":
		res, rerr := s.handleToolCall(ctx, req.Params)
		if rerr != nil {
			write(errResp(rerr.Code, req.ID, rerr.Message))
			return
		}
		write(okResp(req.ID, res))
	case "resources/list":
		write(okResp(req.ID, map[string]any{"resources": []any{}}))
	case "prompts/list":
		write(okResp(req.ID, map[string]any{"prompts": []any{}}))
	default:
		write(errResp(-32601, req.ID, "method not found: "+req.Method))
	}
}

func (s *server) handleInitialize(params json.RawMessage) any {
	proto := "2024-11-05"
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.ProtocolVersion != "" {
		proto = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": proto,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    "outgist",
			"title":   "outgist — context compressor for coding agents",
			"version": s.opt.Version,
		},
		"instructions": "outgist compresses noisy command output. Call run to execute a command and receive a compact digest with an id. " +
			"The full output is stored locally. Do NOT re-run a failing command to see more output; call recall with the id first.",
	}
}

func (s *server) tools() []toolDef {
	runDesc := "Run a shell command and return a compact digest of its output (default budget 1500 tokens) instead of the raw log. " +
		"The digest always keeps exit code, first error, file:line locations, summary counts, original size, timing and a recall hint; " +
		"full output is stored locally under an id. A non-zero exit code is reported inside the digest, not as a tool error. " +
		"Do NOT re-run a failing command to see more output; call recall with the id first. " +
		"Use raw=true only when the complete output is genuinely required."
	recallDesc := "Retrieve original output lines for a previous run id: the digest (no grep and no line range), a grep search with optional context, or an exact line range. " +
		"Results are paginated by max_bytes; if truncated, pass next_after_line as after_line to continue. Prefer recall over re-running commands."
	listDesc := "List recent runs (newest first) with id, command, exit code, kind and compression ratio. Use this to find a run id for recall."

	return []toolDef{
		{
			Name:        "run",
			Description: runDesc,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command":       map[string]any{"type": "string", "description": "Shell command line to run (executed via cmd /C on Windows, sh -c elsewhere)."},
					"timeout_sec":   map[string]any{"type": "number", "description": "Kill the command after this many seconds (default 300, max 3600)."},
					"budget_tokens": map[string]any{"type": "integer", "description": "Digest token budget, 300-8000 (default 1500)."},
					"raw":           map[string]any{"type": "boolean", "description": "Return the full original output instead of a digest (default false)."},
				},
				"required":             []string{"command"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "recall",
			Description: recallDesc,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":         map[string]any{"type": "string", "description": "Run id from run or list_runs."},
					"grep":       map[string]any{"type": "string", "description": "Case-insensitive substring to search for in the original output."},
					"regex":      map[string]any{"type": "boolean", "description": "Treat grep as a Go regular expression (forces a full scan)."},
					"start_line": map[string]any{"type": "integer", "description": "First line of a 1-based inclusive range."},
					"end_line":   map[string]any{"type": "integer", "description": "Last line of a 1-based inclusive range."},
					"context":    map[string]any{"type": "integer", "description": "Lines of context around each grep match (0-20)."},
					"max_bytes":  map[string]any{"type": "integer", "description": "Maximum text bytes returned (default 8192)."},
					"after_line": map[string]any{"type": "integer", "description": "Only return lines/matches strictly after this line number (pagination)."},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_runs",
			Description: listDesc,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "description": "Maximum number of runs to return (default 20, max 200)."},
				},
				"additionalProperties": false,
			},
		},
	}
}

func (s *server) handleToolCall(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
	}
	switch p.Name {
	case "run":
		return s.callRun(ctx, p.Arguments)
	case "recall":
		return s.callRecall(ctx, p.Arguments)
	case "list_runs":
		return s.callListRuns(ctx, p.Arguments)
	default:
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
	}
}

func (s *server) callRun(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Command      string  `json:"command"`
		TimeoutSec   float64 `json:"timeout_sec"`
		BudgetTokens int     `json:"budget_tokens"`
		Raw          bool    `json:"raw"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
	}
	if strings.TrimSpace(a.Command) == "" {
		return toolError("command is required"), nil
	}
	timeout := a.TimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	if timeout > 3600 {
		timeout = 3600
	}
	var argv []string
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/C", a.Command}
	} else {
		argv = []string{"sh", "-c", a.Command}
	}
	opt := engine.Options{
		Args: argv, Dir: s.opt.Cwd, Stdin: nil,
		Budget: a.BudgetTokens, Timeout: time.Duration(timeout * float64(time.Second)),
		ForceRaw: a.Raw, Cfg: s.opt.Cfg, Store: s.opt.Store,
		Stdout: io.Discard, Stderr: io.Discard,
	}
	res := engine.Run(ctx, opt)
	if res.StartErr != nil {
		return toolError("failed to start command: " + res.StartErr.Error()), nil
	}
	text := res.Digest
	if text == "" {
		text = fmt.Sprintf("(no output; exit %d)", res.ExitCode)
	}
	structured := map[string]any{
		"id":             res.RunID,
		"exit_code":      res.ExitCode,
		"digest":         res.Digest,
		"bytes_in":       res.RawBytes,
		"bytes_out":      res.DigestBytes,
		"tokens_in":      res.EstRawTokens,
		"tokens_out":     res.DigestTokens,
		"truncated":      res.Truncated,
		"mode":           res.Mode,
		"kind":           res.Kind,
		"duration_ms":    res.DurationMs,
		"original_saved": res.OriginalStored,
	}
	return toolResult{
		Content:           []contentBlock{{Type: "text", Text: text}},
		StructuredContent: structured,
	}, nil
}

func (s *server) callRecall(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		ID        string `json:"id"`
		Grep      string `json:"grep"`
		Regex     bool   `json:"regex"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Context   int    `json:"context"`
		MaxBytes  int    `json:"max_bytes"`
		AfterLine int    `json:"after_line"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
	}
	if strings.TrimSpace(a.ID) == "" {
		return toolError("id is required (use list_runs to find a run id)"), nil
	}
	if s.opt.Store == nil {
		return toolError("store is not available in this server session"), nil
	}
	res, err := recall.Recall(ctx, s.opt.Store, recall.Options{
		ID: a.ID, Grep: a.Grep, Regex: a.Regex, StartLine: a.StartLine, EndLine: a.EndLine,
		Context: a.Context, AfterLine: a.AfterLine, MaxBytes: a.MaxBytes,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return toolError(fmt.Sprintf("run %q not found; call list_runs to see available ids", a.ID)), nil
		}
		return toolError("recall failed: " + err.Error()), nil
	}
	structured := map[string]any{
		"id":            res.ID,
		"mode":          res.Mode,
		"lines":         res.Lines,
		"text":          res.Text,
		"truncated":     res.Truncated,
		"matches":       res.Matches,
		"total_matches": res.TotalMatches,
	}
	if res.NextAfterLine > 0 {
		structured["next_after_line"] = res.NextAfterLine
	}
	if res.Note != "" {
		structured["note"] = res.Note
	}
	return toolResult{Content: []contentBlock{{Type: "text", Text: res.Text}}, StructuredContent: structured}, nil
}

func (s *server) callListRuns(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var a struct {
		Limit int `json:"limit"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	if s.opt.Store == nil {
		return toolError("store is not available in this server session"), nil
	}
	runs, err := s.opt.Store.ListRuns(ctx, limit)
	if err != nil {
		return toolError("list_runs failed: " + err.Error()), nil
	}
	type row struct {
		ID         string  `json:"id"`
		Cmd        string  `json:"cmd"`
		TS         int64   `json:"ts"`
		ExitCode   int     `json:"exit_code"`
		Ratio      float64 `json:"ratio"`
		Kind       string  `json:"kind"`
		Mode       string  `json:"mode"`
		BytesIn    int64   `json:"bytes_in"`
		BytesOut   int64   `json:"bytes_out"`
		TokensIn   int     `json:"tokens_in"`
		TokensOut  int     `json:"tokens_out"`
		DurationMs int64   `json:"duration_ms"`
	}
	rows := make([]row, 0, len(runs))
	var b strings.Builder
	for _, r := range runs {
		ratio := 0.0
		if r.Mode == "digest" || r.Mode == "llm" {
			ratio = r.Ratio()
		}
		rows = append(rows, row{ID: r.ID, Cmd: r.Cmd, TS: r.TS, ExitCode: r.ExitCode, Ratio: ratio, Kind: r.Kind, Mode: r.Mode,
			BytesIn: r.RawBytes, BytesOut: r.DigestBytes, TokensIn: r.EstRawTokens, TokensOut: r.DigestTokens, DurationMs: r.DurationMs})
		when := time.UnixMilli(r.TS).Format("01-02 15:04")
		fmt.Fprintf(&b, "%s  %s  exit=%d  %-9s %5.1f%%  %s\n", r.ID, when, r.ExitCode, r.Mode, ratio*100, truncate(r.Cmd, 70))
	}
	text := b.String()
	if text == "" {
		text = "(no runs yet)"
	}
	return toolResult{
		Content:           []contentBlock{{Type: "text", Text: text}},
		StructuredContent: map[string]any{"runs": rows},
	}, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
