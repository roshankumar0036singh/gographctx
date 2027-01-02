package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func TestServerStdioProtocolRouting(t *testing.T) {
	g := graph.New()
	fnNode := graph.Node{
		Kind:       graph.KindFunction,
		Name:       "ProcessOrder",
		QName:      "service::ProcessOrder",
		File:       "service/order.go",
		StartLine:  10,
		EndLine:    25,
		Language:   "go",
		Exported:   true,
		Complexity: 3,
	}
	if _, err := g.AddNode(fnNode); err != nil {
		t.Fatalf("AddNode failed: %v", err)
	}

	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoName:       "demo",
		FixedTimestamp: "2026-11-28T00:00:00Z",
	})

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"find_symbol","arguments":{"name":"Process*"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"unknown/method"}`,
		`{bad json`,
	}, "\n") + "\n"

	var outBuf, errBuf bytes.Buffer
	srv := mcp.NewServer(h, strings.NewReader(input), &outBuf, &errBuf)
	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	// 5 valid ID requests + 1 parse error = 6 responses (notification emits 0 responses).
	if len(lines) != 6 {
		t.Fatalf("expected 6 JSON-RPC responses, got %d:\n%s", len(lines), outBuf.String())
	}

	// 1. initialize response
	var initResp mcp.RPCResponse
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("unmarshal initialize resp: %v", err)
	}
	if initResp.Error != nil {
		t.Fatalf("unexpected initialize error: %+v", initResp.Error)
	}
	initResult, _ := json.Marshal(initResp.Result)
	if !strings.Contains(string(initResult), `"protocolVersion":"2025-03-26"`) || !strings.Contains(string(initResult), `"tools"`) {
		t.Fatalf("unexpected initialize payload: %s", initResult)
	}

	// 2. ping response
	var pingResp mcp.RPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &pingResp); err != nil || pingResp.Error != nil {
		t.Fatalf("unexpected ping resp: %+v err=%v", pingResp, err)
	}

	// 3. tools/list response contains all tools
	var listResp mcp.RPCResponse
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil || listResp.Error != nil {
		t.Fatalf("unexpected tools/list resp: %+v err=%v", listResp, err)
	}
	listJSON, _ := json.Marshal(listResp.Result)
	for _, toolName := range []string{
		"find_symbol", "get_callers", "get_callees", "get_impact", "file_outline",
		"search_code", "repo_overview", "get_hierarchy", "trace_path", "find_references",
		"find_dead_code", "get_dependencies", "get_symbol_source",
	} {
		if !strings.Contains(string(listJSON), `"`+toolName+`"`) {
			t.Fatalf("tools/list missing %q: %s", toolName, listJSON)
		}
	}
	for _, td := range mcp.AllToolDefinitions() {
		if td.Title == "" || td.Annotations == nil || !td.Annotations.ReadOnlyHint || len(td.OutputSchema) == 0 {
			t.Fatalf("tool %q missing TDQS Grade-A metadata (title=%q annotations=%+v hasOutput=%v)", td.Name, td.Title, td.Annotations, len(td.OutputSchema) > 0)
		}
	}

	// 4. tools/call find_symbol result
	var callResp mcp.RPCResponse
	if err := json.Unmarshal([]byte(lines[3]), &callResp); err != nil || callResp.Error != nil {
		t.Fatalf("unexpected tools/call resp: %+v err=%v", callResp, err)
	}
	callJSON, _ := json.Marshal(callResp.Result)
	if !strings.Contains(string(callJSON), "service::ProcessOrder") {
		t.Fatalf("tools/call output missing ProcessOrder: %s", callJSON)
	}

	// 5. unknown method -> -32601
	var methErr mcp.RPCResponse
	_ = json.Unmarshal([]byte(lines[4]), &methErr)
	if methErr.Error == nil || methErr.Error.Code != -32601 {
		t.Fatalf("expected -32601 method not found, got %+v", methErr)
	}

	// 6. parse error -> -32700
	var parseErr mcp.RPCResponse
	_ = json.Unmarshal([]byte(lines[5]), &parseErr)
	if parseErr.Error == nil || parseErr.Error.Code != -32700 {
		t.Fatalf("expected -32700 parse error, got %+v", parseErr)
	}
}

func TestServerContentLengthFramingAndCancelShutdown(t *testing.T) {
	srv := mcp.NewServer(mcp.NewHandler(graph.New(), mcp.FormatterConfig{}), nil, nil, nil)
	_ = srv

	pr, pw := io.Pipe()
	outR, outW := io.Pipe()
	defer func() {
		_ = pw.Close()
		_ = outR.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	s := mcp.NewServer(mcp.NewHandler(graph.New(), mcp.FormatterConfig{}), pr, outW, io.Discard)
	go func() {
		done <- s.Serve(ctx)
	}()

	body := `{"jsonrpc":"2.0","id":"req-cl","method":"ping"}`
	frame := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
	go func() {
		_, _ = io.WriteString(pw, frame)
	}()

	br := bufio.NewReader(outR)
	hdr, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(hdr, "Content-Length:") {
		t.Fatalf("expected Content-Length framed reply, got hdr=%q err=%v", hdr, err)
	}
	_, _ = br.ReadString('\n') // blank separator
	var lenVal int
	_, _ = fmt.Sscanf(strings.TrimSpace(hdr), "Content-Length: %d", &lenVal)
	respBytes := make([]byte, lenVal)
	if _, err := io.ReadFull(br, respBytes); err != nil {
		t.Fatalf("ReadFull framed response failed: %v", err)
	}
	if !strings.Contains(string(respBytes), `"req-cl"`) {
		t.Fatalf("unexpected framed response: %s", respBytes)
	}

	// Verify ctx cancellation shuts down Serve promptly even with open stdin.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned error on cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Serve did not shut down cleanly on context cancel")
	}
}

// stdioWireResponse retains raw result and id tokens so that tests can check
// wire-level response shape and integer IDs without float64 conversion.
type stdioWireResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *mcp.RPCError   `json:"error"`
}

func runStdioRequests(t *testing.T, requests ...string) []stdioWireResponse {
	t.Helper()
	var out bytes.Buffer
	srv := mcp.NewServer(mcp.NewHandler(graph.New(), mcp.FormatterConfig{}),
		strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, io.Discard)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Serve(ctx); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	var responses []stdioWireResponse
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		var response stdioWireResponse
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
			t.Fatalf("invalid JSON-RPC response %q: %v", scanner.Text(), err)
		}
		responses = append(responses, response)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read responses: %v", err)
	}
	return responses
}

func assertStdioEnvelope(t *testing.T, resp stdioWireResponse, id string) {
	t.Helper()
	if resp.JSONRPC != "2.0" || string(resp.ID) != id {
		t.Fatalf("response envelope: jsonrpc=%q id=%s; want 2.0 and %s", resp.JSONRPC, resp.ID, id)
	}
}

func assertStdioSuccess(t *testing.T, resp stdioWireResponse, id string) {
	t.Helper()
	assertStdioEnvelope(t, resp, id)
	if resp.Error != nil || len(resp.Result) == 0 {
		t.Fatalf("expected result without RPC error, got result=%s error=%+v", resp.Result, resp.Error)
	}
}

func TestServerStdioProtocolErrors(t *testing.T) {
	tests := []struct {
		name    string
		request string
		id      string
		code    int
	}{
		{"wrong version", `{"jsonrpc":"1.0","id":0,"method":"ping"}`, "0", -32600},
		{"missing version", `{"id":"version","method":"ping"}`, `"version"`, -32600},
		{"missing method", `{"jsonrpc":"2.0","id":12}`, "12", -32600},
		{"blank method", `{"jsonrpc":"2.0","id":"blank","method":"  "}`, `"blank"`, -32600},
		{"initialize array params", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":[]}`, "1", -32602},
		{"initialize invalid version type", `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":2}}`, "2", -32602},
		{"tools/call missing params", `{"jsonrpc":"2.0","id":3,"method":"tools/call"}`, "3", -32602},
		{"tools/call null params", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":null}`, "4", -32602},
		{"tools/call array params", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":[]}`, "5", -32602},
		{"tools/call missing name", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{}}`, "6", -32602},
		{"tools/call blank name", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":" "}}`, "7", -32602},
		{"tools/call non-string name", `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":9}}`, "8", -32602},
		{"unknown tool", `{"jsonrpc":"2.0","id":"unknown","method":"tools/call","params":{"name":"not_a_tool"}}`, `"unknown"`, -32602},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A valid request after the bad one proves the server can continue
			// processing on the same stdio connection.
			responses := runStdioRequests(t, tt.request,
				`{"jsonrpc":"2.0","id":"next","method":"ping"}`)
			if len(responses) != 2 {
				t.Fatalf("expected error and subsequent ping response, got %+v", responses)
			}
			resp := responses[0]
			assertStdioEnvelope(t, resp, tt.id)
			if resp.Error == nil || resp.Error.Code != tt.code || resp.Error.Message == "" || len(resp.Result) != 0 {
				t.Fatalf("expected RPC error %d without result, got error=%+v result=%s", tt.code, resp.Error, resp.Result)
			}
			assertStdioSuccess(t, responses[1], `"next"`)
		})
	}
}

func TestServerStdioPreservesRequestIDs(t *testing.T) {
	ids := []string{"0", "-42", "9007199254740993", `""`, `"request-\"quoted\""`}
	requests := make([]string, len(ids))
	for i, id := range ids {
		requests[i] = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"ping"}`, id)
	}
	responses := runStdioRequests(t, requests...)
	if len(responses) != len(ids) {
		t.Fatalf("expected %d replies, got %d", len(ids), len(responses))
	}
	for i, id := range ids {
		assertStdioSuccess(t, responses[i], id)
	}
}

func TestServerStdioNotificationsStaySilent(t *testing.T) {
	responses := runStdioRequests(t,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"previous","reason":"cancelled by client"}}`,
		`{"jsonrpc":"2.0","method":"ping"}`,
		`{"jsonrpc":"2.0","method":"unknown/notification"}`,
		`{"jsonrpc":"2.0","id":"after-notifications","method":"ping"}`,
		`{"jsonrpc":"2.0","method":"tools/call"}`,
	)
	if len(responses) != 1 {
		t.Fatalf("notifications must not emit replies; got %+v", responses)
	}
	assertStdioSuccess(t, responses[0], `"after-notifications"`)
}

func TestServerStdioToolArgumentError(t *testing.T) {
	// Invalid arguments to a known tool are reported as a tool result with
	// isError, not an RPC-level error (unlike an invalid tools/call envelope).
	responses := runStdioRequests(t,
		`{"jsonrpc":"2.0","id":"call","method":"tools/call","params":{"name":"get_callers","arguments":{"symbol":""}}}`)
	if len(responses) != 1 {
		t.Fatalf("expected one reply, got %d", len(responses))
	}
	assertStdioSuccess(t, responses[0], `"call"`)
	var result mcp.CallToolResult
	if err := json.Unmarshal(responses[0].Result, &result); err != nil {
		t.Fatalf("invalid tool result: %v", err)
	}
	if !result.IsError || len(result.Content) != 1 || result.Content[0].Type != "text" ||
		!strings.Contains(result.Content[0].Text, "symbol is required") {
		t.Fatalf("expected tool argument error, got %+v", result)
	}
}

func TestServerStdioCancelNotificationOnlyConnection(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out bytes.Buffer
	srv := mcp.NewServer(mcp.NewHandler(graph.New(), mcp.FormatterConfig{}), reader, &out, io.Discard)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	// Keep stdin open after a notification, with no request/response handshake.
	// This differs from the framed request cancellation case above.
	wrote := make(chan error, 1)
	go func() {
		_, err := io.WriteString(writer, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
		wrote <- err
	}()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("write notification: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notification write did not complete")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned error on cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not shut down with stdin open")
	}
	if out.Len() != 0 {
		t.Fatalf("notification emitted unexpected stdout: %q", out.String())
	}
}
