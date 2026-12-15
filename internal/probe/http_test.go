package probe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func TestHTTP_ModernJSONAndRequestScopedSSE(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{name: "json", contentType: "application/json; charset=utf-8", body: `{"jsonrpc":"2.0","id":7,"result":{"supportedVersions":["2026-07-28"],"capabilities":{}}}`},
		{name: "sse", contentType: "text/event-stream", body: ": keepalive\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\ndata: \"id\":7,\"result\":{\"supportedVersions\":[\"2026-07-28\"],\"capabilities\":{}}}\n\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method == http.MethodDelete {
					t.Error("modern request created a legacy session")
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				if got := r.Header.Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q", got)
				}
				if got := r.Header.Get("Accept"); !strings.Contains(got, "application/json") || !strings.Contains(got, "text/event-stream") {
					t.Errorf("Accept = %q", got)
				}
				if got := r.Header.Get("MCP-Protocol-Version"); got != ModernVersion {
					t.Errorf("MCP-Protocol-Version = %q", got)
				}
				if got := r.Header.Get("Mcp-Method"); got != MethodDiscover {
					t.Errorf("Mcp-Method = %q", got)
				}
				payload, _ := io.ReadAll(r.Body)
				if strings.Contains(string(payload), "tools/call") || strings.Contains(string(payload), "resources/read") || strings.Contains(string(payload), "prompts/get") {
					t.Errorf("unsafe method in payload: %s", payload)
				}
				w.Header().Set("Mcp-Session-Id", "CANARY-MODERN-SESSION")
				w.Header().Set("Content-Type", tt.contentType)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()

			transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
			if err != nil {
				t.Fatalf("newHTTPCarrier: %v", err)
			}
			body, meta, callErr := transport.Call(context.Background(), modernDiscoverRequest(7, ModernVersion))
			if callErr != nil {
				t.Fatalf("Call: %v", callErr)
			}
			if meta.HTTPStatus != http.StatusOK || meta.Session || meta.Authenticate {
				t.Fatalf("meta = %+v", meta)
			}
			if closeErr := transport.Close(); closeErr != nil {
				t.Fatalf("Close: %v", closeErr)
			}
			var envelope map[string]any
			if json.Unmarshal(body, &envelope) != nil || envelope["id"] != float64(7) {
				t.Fatalf("decoded body = %q", body)
			}
			if requests.Load() != 1 {
				t.Fatalf("requests = %d, want 1", requests.Load())
			}
		})
	}
}

func TestHTTP_LegacySessionReuseAndDelete(t *testing.T) {
	t.Parallel()

	const session = "CANARY-SESSION-ID"
	var mu sync.Mutex
	var methods []string
	var rpcMethods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()

		if r.Method == http.MethodDelete {
			if got := r.Header.Get("Mcp-Session-Id"); got != session {
				t.Errorf("DELETE session = %q", got)
			}
			if got := r.Header.Get("MCP-Protocol-Version"); got != LegacyVersion {
				t.Errorf("DELETE protocol version = %q", got)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected HTTP method %s", r.Method)
		}
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		mu.Lock()
		rpcMethods = append(rpcMethods, request.Method)
		mu.Unlock()
		if request.Method == MethodInitialize {
			if got := r.Header.Get("Mcp-Session-Id"); got != "" {
				t.Errorf("initial request unexpectedly had session %q", got)
			}
			w.Header().Set("Mcp-Session-Id", session)
		} else {
			if got := r.Header.Get("Mcp-Session-Id"); got != session {
				t.Errorf("%s session = %q", request.Method, got)
			}
			if got := r.Header.Get("MCP-Protocol-Version"); got != LegacyVersion {
				t.Errorf("%s protocol version = %q", request.Method, got)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer server.Close()

	transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
	if err != nil {
		t.Fatalf("newHTTPCarrier: %v", err)
	}
	if _, meta, callErr := transport.Call(context.Background(), legacyInitializeRequest(1, LegacyVersion)); callErr != nil || !meta.Session {
		t.Fatalf("initialize error = %v, meta = %+v", callErr, meta)
	}
	transport.setProtocolVersion(LegacyVersion)
	if notifyErr := transport.Notify(context.Background(), MethodInitialized, json.RawMessage(`{}`)); notifyErr != nil {
		t.Fatalf("Notify: %v", notifyErr)
	}
	if _, _, callErr := transport.Call(context.Background(), listRequest(EraLegacy, 2, MethodToolsList, LegacyVersion)); callErr != nil {
		t.Fatalf("list: %v", callErr)
	}
	if closeErr := transport.Close(); closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(methods, ",") != "POST,POST,POST,DELETE" {
		t.Fatalf("HTTP methods = %v", methods)
	}
	if strings.Join(rpcMethods, ",") != "initialize,notifications/initialized,tools/list" {
		t.Fatalf("RPC methods = %v", rpcMethods)
	}
}

func TestHTTP_AuthenticationIsTypedAndRedacted(t *testing.T) {
	t.Parallel()

	const headerCanary = "CANARY-AUTHORIZATION"
	const challengeCanary = "CANARY-CHALLENGE"
	const bodyCanary = "CANARY-RESPONSE-BODY"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != headerCanary {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+challengeCanary+`"`)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, bodyCanary)
	}))
	defer server.Close()

	transport, err := newHTTPCarrier(diag.NewSecret(server.URL+"/CANARY-PATH?token=CANARY-QUERY"), map[string]diag.Secret{
		"Authorization": diag.NewSecret(headerCanary),
	}, 4096)
	if err != nil {
		t.Fatalf("newHTTPCarrier: %v", err)
	}
	_, meta, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
	var probeErr *Error
	if !errors.As(callErr, &probeErr) || probeErr.Kind != ErrorAuth || probeErr.Stage != StageDiscover || !probeErr.Authenticate {
		t.Fatalf("error = %#v", callErr)
	}
	if meta.HTTPStatus != http.StatusUnauthorized || !meta.Authenticate {
		t.Fatalf("meta = %+v", meta)
	}
	text := callErr.Error()
	for _, canary := range []string{headerCanary, challengeCanary, bodyCanary, "CANARY-PATH", "CANARY-QUERY"} {
		if strings.Contains(text, canary) {
			t.Fatalf("error leaked %q: %q", canary, text)
		}
	}
	if allowsLegacyFallback(probeErr, meta.HTTPStatus) {
		t.Fatal("authentication failure allowed legacy fallback")
	}
}

func TestHTTP_RedirectsStayOnExactOrigin(t *testing.T) {
	t.Parallel()

	t.Run("same origin bounded", func(t *testing.T) {
		var hops atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hops.Add(1)
			if n <= 3 {
				http.Redirect(w, r, "/hop", http.StatusTemporaryRedirect)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}))
		defer server.Close()
		transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion)); callErr != nil {
			t.Fatalf("Call: %v", callErr)
		}
		if hops.Load() != 4 {
			t.Fatalf("hops = %d, want 4 requests", hops.Load())
		}
	})

	t.Run("same origin fourth redirect rejected", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion)); callErr == nil {
			t.Fatal("fourth redirect succeeded")
		}
		if requests.Load() != 4 {
			t.Fatalf("requests = %d, want initial plus three redirects", requests.Load())
		}
	})

	t.Run("method-changing redirect rejected before authenticated GET", func(t *testing.T) {
		const headerValue = "CANARY-METHOD-REDIRECT"
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.Method != http.MethodPost {
				t.Errorf("redirected method = %s", r.Method)
			}
			http.Redirect(w, r, "/other", http.StatusFound)
		}))
		defer server.Close()
		transport, err := newHTTPCarrier(diag.NewSecret(server.URL), map[string]diag.Secret{
			"Authorization": diag.NewSecret(headerValue),
		}, 4096)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion)); callErr == nil {
			t.Fatal("method-changing redirect succeeded")
		}
		if requests.Load() != 1 {
			t.Fatalf("requests = %d, want only initial POST", requests.Load())
		}
	})

	t.Run("cross origin rejects before secret forwarding", func(t *testing.T) {
		const secret = "CANARY-REDIRECT-SECRET"
		var received atomic.Bool
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Custom-Secret") != "" {
				received.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}))
		defer second.Close()
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, second.URL, http.StatusTemporaryRedirect)
		}))
		defer first.Close()

		transport, err := newHTTPCarrier(diag.NewSecret(first.URL), map[string]diag.Secret{
			"Authorization":   diag.NewSecret(secret),
			"X-Custom-Secret": diag.NewSecret("CANARY-CUSTOM-SECRET"),
		}, 4096)
		if err != nil {
			t.Fatal(err)
		}
		_, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
		if callErr == nil {
			t.Fatal("cross-origin redirect succeeded")
		}
		if received.Load() {
			t.Fatal("secret header reached redirected origin")
		}
		if strings.Contains(callErr.Error(), secret) || strings.Contains(callErr.Error(), second.URL) {
			t.Fatalf("redirect error leaked details: %v", callErr)
		}
	})
}

func TestHTTP_SSEReturnsBeforeStreamEOF(t *testing.T) {
	requestDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(requestDone)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, callErr := transport.Call(ctx, modernDiscoverRequest(1, ModernVersion)); callErr != nil {
		t.Fatalf("Call waited for SSE EOF: %v", callErr)
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("SSE response body was not closed")
	}
}

func TestHTTP_BoundsTimeoutAndNoRetry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		delay       time.Duration
		kind        ErrorKind
	}{
		{name: "oversized json", status: 200, contentType: "application/json", body: strings.Repeat("x", 65), kind: ErrorMalformed},
		{name: "oversized sse event", status: 200, contentType: "text/event-stream", body: "data: " + strings.Repeat("x", 65) + "\n\n", kind: ErrorMalformed},
		{name: "unexpected content type", status: 200, contentType: "text/plain", body: `{}`, kind: ErrorMalformed},
		{name: "server failure", status: 503, contentType: "text/plain", body: "CANARY-UPSTREAM", kind: ErrorTransport},
		{name: "timeout", status: 200, contentType: "application/json", body: `{}`, delay: 100 * time.Millisecond, kind: ErrorTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if tt.delay > 0 {
					time.Sleep(tt.delay)
				}
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 64)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if tt.delay > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
			}
			_, _, callErr := transport.Call(ctx, modernDiscoverRequest(1, ModernVersion))
			var probeErr *Error
			if !errors.As(callErr, &probeErr) || probeErr.Kind != tt.kind {
				t.Fatalf("error = %#v, want kind %s", callErr, tt.kind)
			}
			if calls.Load() != 1 {
				t.Fatalf("calls = %d, want no retry", calls.Load())
			}
			if strings.Contains(callErr.Error(), tt.body) || strings.Contains(callErr.Error(), server.URL) {
				t.Fatalf("error leaked remote/configured data: %v", callErr)
			}
		})
	}
}

func TestHTTP_NoRetryTransportFailures(t *testing.T) {
	t.Parallel()

	t.Run("dns", func(t *testing.T) {
		transport, err := newHTTPCarrier(diag.NewSecret("http://unresolved.invalid"), nil, 4096)
		if err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		transport.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, &net.DNSError{Err: "no such host", Name: "CANARY-HOST"}
		})
		_, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
		var probeErr *Error
		if !errors.As(callErr, &probeErr) || probeErr.Kind != ErrorTransport || calls.Load() != 1 {
			t.Fatalf("error = %#v, calls = %d", callErr, calls.Load())
		}
		if strings.Contains(callErr.Error(), "CANARY-HOST") {
			t.Fatalf("DNS error leaked endpoint: %v", callErr)
		}
	})

	t.Run("tls verification", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}))
		defer server.Close()
		transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
		if err != nil {
			t.Fatal(err)
		}
		_, _, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
		var probeErr *Error
		if !errors.As(callErr, &probeErr) || probeErr.Kind != ErrorTransport {
			t.Fatalf("error = %#v", callErr)
		}
		if calls.Load() != 0 {
			t.Fatalf("handler calls = %d after failed TLS verification", calls.Load())
		}
	})
}

func TestHTTP_ClearNonAuthLegacyEvidenceOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status int
		want   bool
	}{
		{status: http.StatusNotFound, want: true},
		{status: http.StatusBadRequest, want: true},
		{status: http.StatusMethodNotAllowed, want: true},
		{status: http.StatusRequestTimeout, want: false},
		{status: http.StatusTooManyRequests, want: false},
		{status: http.StatusUnauthorized, want: false},
		{status: http.StatusForbidden, want: false},
		{status: http.StatusInternalServerError, want: false},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.status == http.StatusUnauthorized {
					w.Header().Set("WWW-Authenticate", "Bearer CANARY")
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, "CANARY-BODY")
			}))
			defer server.Close()
			transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
			if err != nil {
				t.Fatal(err)
			}
			_, meta, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
			var probeErr *Error
			if !errors.As(callErr, &probeErr) {
				t.Fatalf("error = %#v", callErr)
			}
			if got := allowsLegacyFallback(probeErr, meta.HTTPStatus); got != tt.want {
				t.Fatalf("allowsLegacyFallback = %v, want %v (error %v)", got, tt.want, probeErr)
			}
		})
	}
}

func TestHTTP_ErrorBodyDecidesFallback(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		status int
		body   string
		code   int64
		want   bool
	}{
		{name: "unsupported version", status: 400, body: `{"jsonrpc":"2.0","id":1,"error":{"code":-32022,"message":"CANARY-BODY","data":{"supported":["2027-01-01"]}}}`, code: -32022},
		{name: "header mismatch without id", status: 400, body: `{"jsonrpc":"2.0","error":{"code":-32020,"message":"CANARY-BODY"}}`, code: -32020},
		{name: "legacy code", status: 400, body: `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"CANARY-BODY"}}`, code: -32000, want: true},
		{name: "method not found", status: 404, body: `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"CANARY-BODY"}}`, code: -32601, want: true},
		{name: "oversized", status: 400, body: `{"jsonrpc":"2.0","error":{"code":-32022,"message":"` + strings.Repeat("x", 4096) + `"}}`, want: true},
		{name: "not JSON-RPC", status: 400, body: `{"error":{"code":-32022}}`, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			transport, err := newHTTPCarrier(diag.NewSecret(server.URL), nil, 4096)
			if err != nil {
				t.Fatal(err)
			}
			_, meta, callErr := transport.Call(context.Background(), modernDiscoverRequest(1, ModernVersion))
			var probeErr *Error
			if !errors.As(callErr, &probeErr) || strings.Contains(callErr.Error(), "CANARY") {
				t.Fatalf("error = %#v", callErr)
			}
			if tt.code == 0 && (probeErr.Kind != ErrorHandshake || probeErr.RPCCode != nil) {
				t.Fatalf("error = %v, want handshake", probeErr)
			}
			if tt.code != 0 && (probeErr.Kind != ErrorRPC || probeErr.RPCCode == nil || *probeErr.RPCCode != tt.code) {
				t.Fatalf("error = %v, want code %d", probeErr, tt.code)
			}
			if got := allowsLegacyFallback(probeErr, meta.HTTPStatus); got != tt.want {
				t.Fatalf("allowsLegacyFallback = %v, want %v", got, tt.want)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}
