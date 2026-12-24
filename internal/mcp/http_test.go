package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func newHTTPTestServer() *mcp.Server {
	g := graph.New()
	fileUID, _ := g.AddNode(graph.Node{Kind: graph.KindFile, Name: "pkg/svc.go", QName: "pkg/svc.go", File: "pkg/svc.go", Language: "go"})
	fnUID, _ := g.AddNode(graph.Node{Kind: graph.KindFunction, Name: "Handle", QName: "pkg::Handle", File: "pkg/svc.go", Language: "go", Exported: true, StartLine: 10, EndLine: 14})
	_ = g.AddEdge(graph.Edge{Source: fileUID, Target: fnUID, Kind: graph.EdgeContains, Tier: graph.TierStructural})
	return mcp.NewServer(mcp.NewHandler(g, mcp.FormatterConfig{RepoRoot: "."}), nil, nil, &bytes.Buffer{})
}

func TestNormalizeHTTPListenAddr(t *testing.T) {
	cases := map[string]string{
		"":               "127.0.0.1:8765",
		"default":        "127.0.0.1:8765",
		":9090":          "127.0.0.1:9090",
		"127.0.0.1:8123": "127.0.0.1:8123",
	}
	for in, want := range cases {
		if got := mcp.NormalizeHTTPListenAddr(in); got != want {
			t.Fatalf("NormalizeHTTPListenAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTTPMCPStreamableAndSSETransport(t *testing.T) {
	srv := newHTTPTestServer()
	ts := httptest.NewServer(srv.HTTPHandler())
	defer ts.Close()

	// 1. initialize returns session header + capabilities.
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`
	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(initReq))
	if err != nil {
		t.Fatalf("POST /mcp initialize failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatalf("expected non-empty Mcp-Session-Id header")
	}
	var rpcResp mcp.RPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		t.Fatalf("decode initialize response failed: %v", err)
	}
	if rpcResp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", rpcResp.Error)
	}

	// 2. Notification returns 202 Accepted with no body.
	notifResp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil {
		t.Fatalf("POST /mcp notification failed: %v", err)
	}
	_ = notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", notifResp.StatusCode)
	}

	// 3. Concurrent tools/list and tools/call checks thread safety under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
			if idx%2 == 1 {
				payload = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"find_symbol","arguments":{"name":"Handle"}}}`
			}
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Mcp-Session-Id", sessionID)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("concurrent POST /mcp failed: %v", err)
				return
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != http.StatusOK {
				t.Errorf("concurrent POST /mcp status = %d", res.StatusCode)
				return
			}
			var r mcp.RPCResponse
			if err := json.NewDecoder(res.Body).Decode(&r); err != nil || r.Error != nil {
				t.Errorf("bad concurrent RPC reply: err=%v rpcErr=%+v", err, r.Error)
			}
		}(i)
	}
	wg.Wait()

	// 4. Negative security check: reject non-localhost Origin header.
	badReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	badReq.Header.Set("Origin", "https://evil.example.com")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("Origin check request failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for external Origin, got %d", badResp.StatusCode)
	}

	// 5. Legacy SSE endpoint emits endpoint event and shuts down cleanly on cancel.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/sse", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if ct := sseResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream content type, got %q", ct)
	}
	br := bufio.NewReader(sseResp.Body)
	evLine, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(evLine, "event: endpoint") {
		t.Fatalf("expected event: endpoint, got %q err=%v", evLine, err)
	}
	sseCancel()
}

func TestServeHTTPGracefulShutdown(t *testing.T) {
	srv := newHTTPTestServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.ServeHTTP(ctx, "127.0.0.1:0")
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHTTP returned error on cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("ServeHTTP did not shut down cleanly on context cancel")
	}
}
