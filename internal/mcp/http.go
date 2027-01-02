package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// DefaultHTTPAddr is the default loopback listen address when --http is specified with a bare port.
const DefaultHTTPAddr = "127.0.0.1:8765"

const maxHTTPBodyBytes = 4 << 20 // 4 MiB

// HTTPOptions configures the optional HTTP bearer authentication, remote-bind guard,
// and CORS origin allowlist.
type HTTPOptions struct {
	AuthToken           string
	AllowInsecureRemote bool
	AllowedOrigins      []string // CORS origin allowlist; defaults to loopback origins (localhost/127.0.0.1/::1) when empty
}

// NormalizeHTTPListenAddr resolves shorthand addresses (e.g. ":8765" or "default")
// while keeping loopback 127.0.0.1 as the default host for safety.
func NormalizeHTTPListenAddr(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "", "true", "default":
		return DefaultHTTPAddr
	}
	if strings.HasPrefix(trimmed, ":") {
		return "127.0.0.1" + trimmed
	}
	return trimmed
}

// ValidateHTTPListenAddr refuses non-loopback binds unless they are explicitly authorized.
func ValidateHTTPListenAddr(addr string, options HTTPOptions) error {
	listenAddr := NormalizeHTTPListenAddr(addr)
	if strings.TrimSpace(options.AuthToken) != "" || options.AllowInsecureRemote {
		return nil
	}

	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return fmt.Errorf("invalid HTTP listen address %q: %w", listenAddr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing non-loopback HTTP bind %q without --auth-token or --allow-insecure-remote", listenAddr)
	}
	return nil
}

// ServeHTTP starts the MCP Streamable HTTP + SSE server on addr until ctx is canceled.
func (s *Server) ServeHTTP(ctx context.Context, addr string) error {
	return s.ServeHTTPWithOptions(ctx, addr, HTTPOptions{})
}

// ServeHTTPWithOptions starts the HTTP server with optional bearer authentication.
func (s *Server) ServeHTTPWithOptions(ctx context.Context, addr string, options HTTPOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	listenAddr := NormalizeHTTPListenAddr(addr)
	if err := ValidateHTTPListenAddr(listenAddr, options); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("mcp http listen %s: %w", listenAddr, err)
	}
	defer func() { _ = ln.Close() }()

	s.logErr("gographctx MCP HTTP/SSE listening on http://%s/mcp (SSE: /sse)\n", ln.Addr().String())

	httpSrv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           s.HTTPHandlerWithAuth(options.AuthToken, options.AllowedOrigins...),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		return <-errCh
	case err := <-errCh:
		return err
	}
}

// ServeHTTPWithSignals runs ServeHTTP with SIGINT/SIGTERM handling.
func ServeHTTPWithSignals(ctx context.Context, handler *Handler, addr string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := NewServer(handler, nil, nil, os.Stderr)
	return srv.ServeHTTP(sigCtx, addr)
}

// HTTPHandler returns an http.Handler implementing MCP Streamable HTTP (/mcp),
// legacy HTTP+SSE (/sse + /message), and /healthz.
func (s *Server) HTTPHandler() http.Handler {
	return s.HTTPHandlerWithAuth("")
}

// HTTPHandlerWithAuth returns an HTTP handler protected by a bearer token when one is configured.
// allowedOrigins is the CORS origin allowlist; when empty, only loopback origins are allowed.
func (s *Server) HTTPHandlerWithAuth(token string, allowedOrigins ...string) http.Handler {
	var (
		sessMu   sync.RWMutex
		sessions = make(map[string]struct{})
	)
	mux := http.NewServeMux()

	originAllowed := func(origin string) bool {
		return isAllowedOrigin(origin, allowedOrigins)
	}

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, "{\"status\":\"ok\",\"version\":%q}\n", s.version)
		}
	})

	handleJSONRPCPost := func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSONRPCErrorHTTP(w, http.StatusRequestEntityTooLarge, rpcErrInvalidRequest, "request body too large")
				return
			}
			http.Error(w, fmt.Sprintf("read body: %v", err), http.StatusBadRequest)
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 {
			writeJSONRPCErrorHTTP(w, http.StatusBadRequest, rpcErrInvalidRequest, "empty request body")
			return
		}

		// Handle JSON-RPC batch payloads as well as single requests.
		if trimmed[0] == '[' {
			var batch []json.RawMessage
			if err := json.Unmarshal(trimmed, &batch); err != nil {
				writeJSONRPCErrorHTTP(w, http.StatusBadRequest, rpcErrParseError, err.Error())
				return
			}
			var responses []*RPCResponse
			for _, item := range batch {
				if resp := s.handleRawMessage(r.Context(), item); resp != nil {
					responses = append(responses, resp)
				}
			}
			if len(responses) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			writeJSONResponseHTTP(w, r, responses, "")
			return
		}

		resp := s.handleRawMessage(r.Context(), trimmed)
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		var sessionID string
		var probe struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(trimmed, &probe) == nil && probe.Method == "initialize" && resp.Error == nil {
			sessionID = strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
			if sessionID == "" {
				sessionID = newHTTPSessionID()
			}
			sessMu.Lock()
			sessions[sessionID] = struct{}{}
			sessMu.Unlock()
		}
		writeJSONResponseHTTP(w, r, resp, sessionID)
	}

	serveSSE := func(w http.ResponseWriter, r *http.Request, emitEndpoint bool) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		sessionID := newHTTPSessionID()
		sessMu.Lock()
		sessions[sessionID] = struct{}{}
		sessMu.Unlock()
		defer func() {
			sessMu.Lock()
			delete(sessions, sessionID)
			sessMu.Unlock()
		}()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("Mcp-Session-Id", sessionID)
		w.WriteHeader(http.StatusOK)

		if emitEndpoint {
			_, _ = fmt.Fprintf(w, "event: endpoint\ndata: /message?sessionId=%s\n\n", sessionID)
		} else {
			_, _ = fmt.Fprint(w, ": connected\n\n")
		}
		flusher.Flush()

		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}

	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if !originAllowed(r.Header.Get("Origin")) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodPost:
			handleJSONRPCPost(w, r)
		case http.MethodGet:
			serveSSE(w, r, false)
		case http.MethodDelete:
			if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
				sessMu.Lock()
				delete(sessions, sid)
				sessMu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
		if !originAllowed(r.Header.Get("Origin")) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		serveSSE(w, r, true)
	})

	mux.HandleFunc("/message", func(w http.ResponseWriter, r *http.Request) {
		if !originAllowed(r.Header.Get("Origin")) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handleJSONRPCPost(w, r)
	})

	token = strings.TrimSpace(token)
	if token == "" {
		return mux
	}
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			unauthorizedHTTP(w)
			return
		}
		provided := sha256.Sum256([]byte(fields[1]))
		if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
			unauthorizedHTTP(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func unauthorizedHTTP(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func (s *Server) logErr(format string, args ...any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, _ = fmt.Fprintf(s.errOut, format, args...)
}

func writeJSONResponseHTTP(w http.ResponseWriter, r *http.Request, payload any, sessionID string) {
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sessionID != "" {
		w.Header().Set("Mcp-Session-Id", sessionID)
	}
	w.Header().Set("Cache-Control", "no-store")
	if wantsSSEOnly(r.Header.Get("Accept")) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(data, '\n'))
}

func writeJSONRPCErrorHTTP(w http.ResponseWriter, status int, code int, msg string) {
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      json.RawMessage("null"),
		Error:   &RPCError{Code: code, Message: msg},
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func wantsSSEOnly(accept string) bool {
	if accept == "" {
		return false
	}
	lower := strings.ToLower(accept)
	return strings.Contains(lower, "text/event-stream") &&
		!strings.Contains(lower, "application/json") &&
		!strings.Contains(lower, "*/*")
}

func isAllowedOrigin(origin string, allowedOrigins []string) bool {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Built-in safe defaults (loopback).
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	// User-specified CORS allowlist (--cors-origin).
	for _, allowed := range allowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			continue
		}
		// Exact origin match (scheme + host:port).
		if strings.EqualFold(allowed, trimmed) {
			return true
		}
		au, err := url.Parse(allowed)
		if err != nil {
			continue
		}
		if au.Scheme == "" {
			// Bare hostname without a scheme: match hostname only.
			if au2, perr := url.Parse("http://" + allowed); perr == nil {
				if strings.ToLower(au2.Hostname()) == host {
					return true
				}
			}
			continue
		}
		// Origin with a scheme: match scheme + host:port exactly (no scheme/port downgrade).
		if strings.EqualFold(au.Scheme, u.Scheme) && strings.EqualFold(au.Host, u.Host) {
			return true
		}
	}
	return false
}

func newHTTPSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ggctx-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
