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

func TestValidateHTTPListenAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		options mcp.HTTPOptions
		wantErr bool
	}{
		{name: "default loopback", addr: ":8765"},
		{name: "IPv4 loopback", addr: "127.0.0.1:8765"},
		{name: "IPv6 loopback", addr: "[::1]:8765"},
		{name: "remote rejected", addr: "0.0.0.0:8765", wantErr: true},
		{name: "IPv6 wildcard rejected", addr: "[::]:8765", wantErr: true},
		{name: "token permits remote", addr: "0.0.0.0:8765", options: mcp.HTTPOptions{AuthToken: "secret"}},
		{name: "explicit override permits remote", addr: "0.0.0.0:8765", options: mcp.HTTPOptions{AllowInsecureRemote: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mcp.ValidateHTTPListenAddr(tt.addr, tt.options)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateHTTPListenAddr(%q) error = %v, wantErr %t", tt.addr, err, tt.wantErr)
			}
		})
	}
}

func TestHTTPBearerAuth(t *testing.T) {
	handler := newHTTPTestServer().HTTPHandlerWithAuth("test-secret")
	tests := []struct {
		name          string
		authorization string
	}{
		{name: "missing"},
		{name: "wrong scheme", authorization: "Basic test-secret"},
		{name: "wrong token", authorization: "Bearer other-secret"},
		{name: "extra fields", authorization: "Bearer test-secret extra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			req.Header.Set("Content-Type", "application/json")
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Fatalf("WWW-Authenticate = %q, want Bearer", got)
			}
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-secret")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized request status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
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

func TestHTTPConcurrentSSELifecycleAndSessionDeletes(t *testing.T) {
	ts := httptest.NewServer(newHTTPTestServer().HTTPHandler())
	defer ts.Close()

	const clients = 24
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sse", nil)
			if err != nil {
				t.Errorf("create SSE request: %v", err)
				cancel()
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("open SSE stream: %v", err)
				cancel()
				return
			}
			sessionID := resp.Header.Get("Mcp-Session-Id")
			if sessionID == "" {
				t.Error("SSE response missing Mcp-Session-Id")
				_ = resp.Body.Close()
				cancel()
				return
			}
			line, err := bufio.NewReader(resp.Body).ReadString('\n')
			if err != nil || !strings.HasPrefix(line, "event: endpoint") {
				t.Errorf("read SSE endpoint event: line=%q err=%v", line, err)
			}
			cancel()
			_ = resp.Body.Close()

			deleteReq, err := http.NewRequest(http.MethodDelete, ts.URL+"/mcp", nil)
			if err != nil {
				t.Errorf("create session delete request: %v", err)
				return
			}
			deleteReq.Header.Set("Mcp-Session-Id", sessionID)
			deleteResp, err := http.DefaultClient.Do(deleteReq)
			if err != nil {
				t.Errorf("delete session: %v", err)
				return
			}
			_ = deleteResp.Body.Close()
			if deleteResp.StatusCode != http.StatusNoContent {
				t.Errorf("DELETE /mcp status = %d, want %d", deleteResp.StatusCode, http.StatusNoContent)
			}
		}()
	}
	wg.Wait()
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

func TestHTTPCORSOriginAllowlist(t *testing.T) {
	tests := []struct {
		name           string
		allowedOrigins []string
		origin         string
		wantForbidden  bool
	}{
		{name: "default loopback localhost allowed", origin: "http://localhost", wantForbidden: false},
		{name: "default 127.0.0.1 allowed", origin: "http://127.0.0.1", wantForbidden: false},
		{name: "default IPv6 ::1 allowed", origin: "http://[::1]", wantForbidden: false},
		{name: "default external origin rejected", origin: "https://evil.example.com", wantForbidden: true},
		{name: "no origin header allowed", origin: "", wantForbidden: false},
		{name: "custom origin allowed", allowedOrigins: []string{"https://example.com"}, origin: "https://example.com", wantForbidden: false},
		{name: "custom origin case-insensitive", allowedOrigins: []string{"https://Example.COM"}, origin: "https://example.com", wantForbidden: false},
		{name: "custom origin not in allowlist rejected", allowedOrigins: []string{"https://example.com"}, origin: "https://other.example.com", wantForbidden: true},
		{name: "custom origin subdomain not matched", allowedOrigins: []string{"https://example.com"}, origin: "https://sub.example.com", wantForbidden: true},
		{name: "custom origin scheme downgrade rejected", allowedOrigins: []string{"https://example.com"}, origin: "http://example.com", wantForbidden: true},
		{name: "custom origin port mismatch rejected", allowedOrigins: []string{"https://example.com"}, origin: "https://example.com:9999", wantForbidden: true},
		{name: "custom bare hostname matched by hostname only", allowedOrigins: []string{"example.com"}, origin: "http://example.com", wantForbidden: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newHTTPTestServer().HTTPHandlerWithAuth("", tt.allowedOrigins...)
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", tt.origin)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if tt.wantForbidden {
				if rec.Code != http.StatusForbidden {
					t.Fatalf("origin %q status = %d, want %d", tt.origin, rec.Code, http.StatusForbidden)
				}
			} else if rec.Code == http.StatusForbidden {
				t.Fatalf("origin %q unexpectedly forbidden, got %d", tt.origin, rec.Code)
			}
		})
	}
}

func TestHTTPBodySizeLimitReturns413(t *testing.T) {
	srv := newHTTPTestServer()
	ts := httptest.NewServer(srv.HTTPHandler())
	defer ts.Close()

	// Under-limit body still succeeds (ping returns 200, method-not-found body is fine).
	smallReq, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatalf("create small request: %v", err)
	}
	smallReq.Header.Set("Content-Type", "application/json")
	smallResp, err := http.DefaultClient.Do(smallReq)
	if err != nil {
		t.Fatalf("POST small body failed: %v", err)
	}
	_ = smallResp.Body.Close()
	if smallResp.StatusCode == http.StatusForbidden {
		t.Fatalf("small body request unexpectedly forbidden")
	}

	// Over-limit body (4 MiB + 1 byte) must yield 413 with a JSON-RPC error.
	oversize := strings.Repeat("a", 4<<20+1)
	bigReq, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(oversize))
	if err != nil {
		t.Fatalf("create oversize request: %v", err)
	}
	bigReq.Header.Set("Content-Type", "application/json")
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("POST oversize body failed: %v", err)
	}
	defer func() { _ = bigResp.Body.Close() }()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Payload Too Large, got %d", bigResp.StatusCode)
	}
	var rpcResp mcp.RPCResponse
	if err := json.NewDecoder(bigResp.Body).Decode(&rpcResp); err != nil {
		t.Fatalf("decode JSON-RPC error response: %v", err)
	}
	if rpcResp.Error == nil {
		t.Fatalf("expected JSON-RPC error in 413 response")
	}
}
