package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func TestProbe_ModernListsAndForbiddenMethods(t *testing.T) {
	transport := &scriptedCarrier{call: func(request wireRequest) ([]byte, wireMeta, error) {
		switch request.Method {
		case MethodDiscover:
			return probeRPCResult(request.ID, `{"protocolVersion":"`+ModernVersion+`","capabilities":{"tools":{},"resources":{},"prompts":{}},"resultType":"complete","ttlMs":1000,"cacheScope":"private"}`), wireMeta{}, nil
		case MethodToolsList:
			assertFirstPage(t, request)
			return probeRPCResult(request.ID, `{"tools":[{},{}],"nextCursor":"CANARY","resultType":"complete","ttlMs":1000,"cacheScope":"private"}`), wireMeta{}, nil
		case MethodResourcesList:
			return probeRPCError(request.ID, -32000), wireMeta{}, nil
		case MethodPromptsList:
			return probeRPCResult(request.ID, `{"prompts":[{}],"resultType":"complete","ttlMs":1000,"cacheScope":"private"}`), wireMeta{}, nil
		default:
			t.Fatalf("forbidden method sent: %s", request.Method)
			return nil, wireMeta{}, errors.New("unreachable")
		}
	}}

	result := probeCarrier(context.Background(), transport, Options{OverallTimeout: time.Second, HandshakeTimeout: time.Second, ListTimeout: time.Second, MaxMessageBytes: 4096}, false)
	if result.Error != nil || result.Era != EraModern || result.ProtocolVersion != ModernVersion {
		t.Fatalf("result = %+v", result)
	}
	if got, want := transport.methods(), []string{MethodDiscover, MethodToolsList, MethodResourcesList, MethodPromptsList}; !reflect.DeepEqual(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
	if len(result.Lists) != 3 || result.Lists[0].Count != 2 || !result.Lists[0].More || result.Lists[1].Error == nil || result.Lists[2].Count != 1 {
		t.Fatalf("lists = %+v", result.Lists)
	}
	if transport.closeCount != 1 || strings.Contains(fmt.Sprintf("%+v", result), "CANARY") {
		t.Fatalf("cleanup/redaction failed: closes=%d result=%+v", transport.closeCount, result)
	}
}

func TestProbe_LegacyFallbackAndRestart(t *testing.T) {
	transport := &scriptedCarrier{call: func(request wireRequest) ([]byte, wireMeta, error) {
		switch request.Method {
		case MethodDiscover:
			return probeRPCError(request.ID, -32601), wireMeta{}, nil
		case MethodInitialize:
			return probeRPCResult(request.ID, `{"protocolVersion":"`+LegacyVersion+`","capabilities":{"tools":{}}}`), wireMeta{}, nil
		case MethodToolsList:
			return probeRPCResult(request.ID, `{"tools":[]}`), wireMeta{}, nil
		default:
			t.Fatalf("forbidden method sent: %s", request.Method)
			return nil, wireMeta{}, errors.New("unreachable")
		}
	}}
	result := probeCarrier(context.Background(), transport, testProbeOptions(), true)
	if result.Error != nil || result.Era != EraLegacy || transport.restarts != 1 {
		t.Fatalf("result/restarts = %+v / %d", result, transport.restarts)
	}
	if got, want := transport.methods(), []string{MethodDiscover, MethodInitialize, MethodToolsList}; !reflect.DeepEqual(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(transport.notifications, []string{MethodInitialized}) {
		t.Fatalf("notifications = %v", transport.notifications)
	}
}

func TestProbe_FallbackSafetyTable(t *testing.T) {
	methodNotFound := int64(-32601)
	unsupported := int64(-32022)
	tests := []struct {
		name      string
		probeErr  *Error
		meta      wireMeta
		stdio     bool
		wantCalls int
	}{
		{name: "http method not found", probeErr: &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &methodNotFound}, wantCalls: 2},
		{name: "http clear legacy", probeErr: &Error{Kind: ErrorHandshake, Stage: StageDiscover}, meta: wireMeta{HTTPStatus: 404}, wantCalls: 2},
		{name: "unsupported version", probeErr: &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &unsupported}, wantCalls: 1},
		{name: "authentication", probeErr: &Error{Kind: ErrorAuth, Stage: StageDiscover, Authenticate: true}, meta: wireMeta{HTTPStatus: 401}, wantCalls: 1},
		{name: "transport", probeErr: &Error{Kind: ErrorTransport, Stage: StageDiscover}, wantCalls: 1},
		{name: "timeout", probeErr: &Error{Kind: ErrorTimeout, Stage: StageDiscover}, wantCalls: 1},
		{name: "server error", probeErr: &Error{Kind: ErrorTransport, Stage: StageDiscover}, meta: wireMeta{HTTPStatus: 500}, wantCalls: 1},
		{name: "stdio exited", probeErr: &Error{Kind: ErrorTransport, Stage: StageDiscover}, stdio: true, wantCalls: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			transport := &scriptedCarrier{call: func(request wireRequest) ([]byte, wireMeta, error) {
				calls++
				if calls == 1 {
					return nil, tc.meta, tc.probeErr
				}
				return probeRPCResult(request.ID, `{"protocolVersion":"`+LegacyVersion+`","capabilities":{}}`), wireMeta{}, nil
			}}
			result := probeCarrier(context.Background(), transport, testProbeOptions(), tc.stdio)
			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d (result %+v)", calls, tc.wantCalls, result)
			}
			if tc.wantCalls == 1 && result.Error == nil {
				t.Fatalf("unsafe fallback accepted: %+v", result)
			}
		})
	}
}

func TestProbe_ErrorsBoundsAndCleanup(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		kind ErrorKind
	}{
		{name: "malformed", body: []byte(`{`), kind: ErrorMalformed},
		{name: "wrong id", body: probeRPCResult(99, `{}`), kind: ErrorMalformed},
		{name: "wrong shape", body: probeRPCResult(1, `{"protocolVersion":"`+ModernVersion+`","capabilities":{}}`), kind: ErrorHandshake},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			transport := &scriptedCarrier{call: func(wireRequest) ([]byte, wireMeta, error) { return tc.body, wireMeta{}, nil }}
			result := probeCarrier(context.Background(), transport, testProbeOptions(), false)
			if result.Error == nil || result.Error.Kind != tc.kind || transport.closeCount != 1 {
				t.Fatalf("result/close = %+v / %d", result, transport.closeCount)
			}
		})
	}

	transport := &scriptedCarrier{call: func(request wireRequest) ([]byte, wireMeta, error) {
		<-requestContextDone(t)
		return nil, wireMeta{}, &Error{Kind: ErrorTimeout, Stage: stageForMethod(request.Method)}
	}}
	options := testProbeOptions()
	options.HandshakeTimeout = 5 * time.Millisecond
	options.OverallTimeout = 20 * time.Millisecond
	result := probeCarrier(context.Background(), transport, options, false)
	if result.Error == nil || result.Error.Kind != ErrorTimeout || transport.closeCount != 1 {
		t.Fatalf("bounded result = %+v, closes=%d", result, transport.closeCount)
	}
}

func TestProbe_HTTPModernJSONAndSSE(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		t.Run(contentType, func(t *testing.T) {
			var mu sync.Mutex
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodPost {
					t.Errorf("forbidden HTTP method: %s", request.Method)
				}
				var message jsonRPCRequest
				if err := json.NewDecoder(request.Body).Decode(&message); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				methods = append(methods, message.Method)
				mu.Unlock()
				result := `{"protocolVersion":"` + ModernVersion + `","capabilities":{"tools":{}},"resultType":"complete","ttlMs":1,"cacheScope":"private"}`
				if message.Method == MethodToolsList {
					result = `{"tools":[{}],"resultType":"complete","ttlMs":1,"cacheScope":"private"}`
				}
				body := probeRPCResult(*message.ID, result)
				writer.Header().Set("Content-Type", contentType)
				if contentType == "text/event-stream" {
					_, _ = fmt.Fprintf(writer, "data: %s\n\n", body)
				} else {
					_, _ = writer.Write(body)
				}
			}))
			defer server.Close()

			result := Probe(context.Background(), clients.Server{Transport: "http", URL: diag.NewSecret(server.URL)}, testProbeOptions())
			if result.Error != nil || len(result.Lists) != 1 || result.Lists[0].Count != 1 {
				t.Fatalf("result = %+v", result)
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(methods, []string{MethodDiscover, MethodToolsList}) {
				t.Fatalf("methods = %v", methods)
			}
		})
	}
}

func TestProbe_CleanupAndUnsupportedTransport(t *testing.T) {
	for _, transport := range []string{"", "sse", "ws", "sdk"} {
		result := Probe(context.Background(), clients.Server{Transport: transport}, testProbeOptions())
		if result.Error == nil || result.Error.Stage != StageStart {
			t.Errorf("transport %q result = %+v", transport, result)
		}
	}
}

func assertFirstPage(t *testing.T, request wireRequest) {
	t.Helper()
	if strings.Contains(string(request.Params), "cursor") {
		t.Fatalf("second page requested: %s", request.Params)
	}
}

func requestContextDone(t *testing.T) <-chan struct{} {
	t.Helper()
	// Replaced by the call context in scriptedCarrier.Call.
	return make(chan struct{})
}

func testProbeOptions() Options {
	return Options{OverallTimeout: time.Second, HandshakeTimeout: time.Second, ListTimeout: time.Second, MaxMessageBytes: 4096}
}

func probeRPCResult(id int64, result string) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, result))
}

func probeRPCError(id, code int64) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":%d,"message":"CANARY"}}`, id, code))
}

type scriptedCarrier struct {
	mu            sync.Mutex
	call          func(wireRequest) ([]byte, wireMeta, error)
	requests      []wireRequest
	notifications []string
	closeCount    int
	restarts      int
}

func (s *scriptedCarrier) Call(ctx context.Context, request wireRequest) ([]byte, wireMeta, error) {
	s.mu.Lock()
	s.requests = append(s.requests, request)
	s.mu.Unlock()
	type response struct {
		body []byte
		meta wireMeta
		err  error
	}
	done := make(chan response, 1)
	go func() {
		body, meta, err := s.call(request)
		done <- response{body: body, meta: meta, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, wireMeta{}, &Error{Kind: ErrorTimeout, Stage: stageForMethod(request.Method), cause: ctx.Err()}
	case result := <-done:
		return result.body, result.meta, result.err
	}
}

func (s *scriptedCarrier) Notify(_ context.Context, method string, _ json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifications = append(s.notifications, method)
	return nil
}

func (s *scriptedCarrier) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCount++
	return nil
}

func (s *scriptedCarrier) RestartLegacy() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restarts++
	return nil
}

func (s *scriptedCarrier) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	methods := make([]string, len(s.requests))
	for index, request := range s.requests {
		methods[index] = request.Method
	}
	return methods
}
