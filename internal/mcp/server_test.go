package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/store"
)

type resp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func runSession(t *testing.T, st *store.Store, cwd string, requests ...string) []resp {
	t.Helper()
	in := strings.Join(requests, "\n") + "\n"
	var out bytes.Buffer
	err := Serve(context.Background(), Options{
		Store: st, Cfg: config.Default(), Version: "0.1.0-test",
		In: strings.NewReader(in), Out: &out, Log: io.Discard, Cwd: cwd,
	})
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resps []resp
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r resp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("response is not valid JSON: %v\n%s", err, line)
		}
		if r.JSONRPC != "2.0" {
			t.Errorf("jsonrpc = %q", r.JSONRPC)
		}
		resps = append(resps, r)
	}
	return resps
}

type toolCallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
}

func decodeResult(t *testing.T, r resp) toolCallResult {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", r.Error)
	}
	var tr toolCallResult
	if err := json.Unmarshal(r.Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v\n%s", err, string(r.Result))
	}
	return tr
}

func TestMCPProtocolAndTools(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cwd := t.TempDir()

	// Phase 1: handshake, tool discovery, error paths, one run.
	resps := runSession(t, st, cwd,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"probe","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_runs","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"recall","arguments":{"id":"ffffff"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"does/not/exist"}`,
		`not json at all`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"unknown_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"run","arguments":{"command":"echo mcp-hello"}}}`,
	)
	if len(resps) != 8 { // notification produces no response
		t.Fatalf("phase1 responses = %d, want 8", len(resps))
	}
	// initialize
	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(resps[0].Result, &initRes); err != nil {
		t.Fatal(err)
	}
	if initRes.ProtocolVersion != "2025-06-18" || initRes.ServerInfo.Name != "outgist" || initRes.ServerInfo.Version != "0.1.0-test" {
		t.Errorf("initialize result = %+v", initRes)
	}
	if _, ok := initRes.Capabilities["tools"]; !ok {
		t.Errorf("missing tools capability: %+v", initRes.Capabilities)
	}

	// tools/list
	var tl struct {
		Tools []toolDef `json:"tools"`
	}
	if err := json.Unmarshal(resps[1].Result, &tl); err != nil {
		t.Fatal(err)
	}
	names := map[string]toolDef{}
	for _, td := range tl.Tools {
		names[td.Name] = td
	}
	for _, want := range []string{"run", "recall", "list_runs"} {
		if _, ok := names[want]; !ok {
			t.Errorf("tool %q missing from tools/list", want)
		}
	}
	if !strings.Contains(names["run"].Description, "Do NOT re-run a failing command") {
		t.Errorf("run description lacks anti-re-run guidance: %q", names["run"].Description)
	}
	if _, ok := names["run"].InputSchema["properties"].(map[string]any)["command"]; !ok {
		t.Errorf("run schema has no command property: %+v", names["run"].InputSchema)
	}

	// list_runs on empty store
	tr := decodeResult(t, resps[2])
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "no runs yet") {
		t.Errorf("empty list_runs = %+v", tr)
	}

	// recall unknown id -> tool error (isError true), not a protocol error
	tr = decodeResult(t, resps[3])
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "not found") {
		t.Errorf("recall unknown id = %+v", tr)
	}

	// unknown method -> JSON-RPC -32601
	if resps[4].Error == nil || resps[4].Error.Code != -32601 {
		t.Errorf("unknown method resp = %+v", resps[4].Error)
	}
	// invalid JSON -> -32700 with null id
	if resps[5].Error == nil || resps[5].Error.Code != -32700 || string(resps[5].ID) != "null" {
		t.Errorf("parse error resp = %+v id=%s", resps[5].Error, resps[5].ID)
	}
	// unknown tool -> -32602
	if resps[6].Error == nil || resps[6].Error.Code != -32602 {
		t.Errorf("unknown tool resp = %+v", resps[6].Error)
	}

	// run echo
	tr = decodeResult(t, resps[7])
	if tr.IsError {
		t.Fatalf("run failed: %+v", tr)
	}
	runID, _ := tr.StructuredContent["id"].(string)
	if len(runID) != 6 {
		t.Fatalf("run id = %q", runID)
	}
	if ec, _ := tr.StructuredContent["exit_code"].(float64); ec != 0 {
		t.Errorf("echo exit_code = %v", tr.StructuredContent["exit_code"])
	}
	if !strings.Contains(tr.Content[0].Text, "mcp-hello") {
		t.Errorf("run text = %q", tr.Content[0].Text)
	}
	if _, ok := tr.StructuredContent["digest"]; !ok {
		t.Errorf("structuredContent lacks digest: %+v", tr.StructuredContent)
	}

	// Phase 2: recall the run, list runs, empty output with non-zero exit.
	resps2 := runSession(t, st, cwd,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"recall","arguments":{"id":"`+runID+`"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"recall","arguments":{"id":"`+runID+`","grep":"mcp-hello"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"list_runs","arguments":{"limit":5}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"run","arguments":{"command":"exit 3","timeout_sec":30}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"recall","arguments":{"id":"`+runID+`","start_line":1,"end_line":1}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"run","arguments":{}}}`,
	)
	if len(resps2) != 6 {
		t.Fatalf("phase2 responses = %d, want 6", len(resps2))
	}
	tr = decodeResult(t, resps2[0])
	if tr.IsError || tr.StructuredContent["mode"] != "digest" || !strings.Contains(tr.Content[0].Text, "mcp-hello") {
		t.Errorf("recall digest = %+v", tr)
	}
	tr = decodeResult(t, resps2[1])
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "mcp-hello") {
		t.Errorf("recall grep = %+v", tr)
	}
	tr = decodeResult(t, resps2[2])
	runs, _ := tr.StructuredContent["runs"].([]any)
	if tr.IsError || len(runs) != 1 {
		t.Errorf("list_runs = %+v", tr)
	}
	tr = decodeResult(t, resps2[3])
	if tr.IsError || tr.StructuredContent["exit_code"].(float64) != 3 {
		t.Errorf("exit 3 run = %+v", tr)
	}
	tr = decodeResult(t, resps2[4])
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "1 | ") {
		t.Errorf("recall line range = %+v", tr)
	}
	tr = decodeResult(t, resps2[5])
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "command is required") {
		t.Errorf("missing command should be a tool error: %+v", tr)
	}
	// The list_runs text should show the recorded run.
	if !strings.Contains(decodeResult(t, resps2[2]).Content[0].Text, runID) {
		t.Errorf("list_runs text missing id %s", runID)
	}
}
