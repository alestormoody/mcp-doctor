package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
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
			return probeRPCResult(request.ID, `{"supportedVersions":["`+ModernVersion+`"],"capabilities":{"tools":{},"resources":{},"prompts":{}},"resultType":"complete","ttlMs":1000,"cacheScope":"private"}`), wireMeta{}, nil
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
	if result.Error != nil || result.Era != EraLegacy || transport.restarts != 1 || transport.protocolVersion != LegacyVersion {
		t.Fatalf("result/restarts = %+v / %d", result, transport.restarts)
	}
	if got, want := transport.methods(), []string{MethodDiscover, MethodInitialize, MethodToolsList}; !reflect.DeepEqual(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(transport.notifications, []string{MethodInitialized}) {
		t.Fatalf("notifications = %v", transport.notifications)
	}
}

func TestProbe_ModernAndLegacyStdioCarrier(t *testing.T) {
	t.Run("modern", func(t *testing.T) {
		process := newFakeOwnedProcess(strings.Join([]string{
			string(probeRPCResult(1, `{"supportedVersions":["`+ModernVersion+`"],"capabilities":{"tools":{}},"resultType":"complete","ttlMs":1,"cacheScope":"private"}`)),
			string(probeRPCResult(2, `{"tools":[],"resultType":"complete","ttlMs":1,"cacheScope":"private"}`)),
		}, "\n") + "\n")
		transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 4096, Starter: fakeStarter(process)})
		if err != nil {
			t.Fatal(err)
		}
		result := probeCarrier(context.Background(), transport, testProbeOptions(), true)
		if result.Error != nil || result.Era != EraModern || len(result.Lists) != 1 || process.closeCount != 1 {
			t.Fatalf("result/close = %+v / %d", result, process.closeCount)
		}
		if written := process.stdin.String(); !strings.Contains(written, `"method":"server/discover"`) || !strings.Contains(written, `"method":"tools/list"`) {
			t.Fatalf("stdio requests = %q", written)
		}
	})

	t.Run("legacy restart", func(t *testing.T) {
		first := newFakeOwnedProcess(string(probeRPCError(1, -32601)) + "\n")
		second := newFakeOwnedProcess(strings.Join([]string{
			string(probeRPCResult(2, `{"protocolVersion":"`+LegacyVersion+`","capabilities":{"prompts":{}}}`)),
			string(probeRPCResult(3, `{"prompts":[]}`)),
		}, "\n") + "\n")
		starts := 0
		transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 4096, Starter: func(processSpec) (ownedProcess, error) {
			starts++
			if starts == 1 {
				return first, nil
			}
			return second, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		result := probeCarrier(context.Background(), transport, testProbeOptions(), true)
		if result.Error != nil || result.Era != EraLegacy || starts != 2 || first.closeCount != 1 || second.closeCount != 1 {
			t.Fatalf("result/starts/closes = %+v / %d / %d,%d", result, starts, first.closeCount, second.closeCount)
		}
		if written := second.stdin.String(); !strings.Contains(written, `"method":"initialize"`) || !strings.Contains(written, `"method":"notifications/initialized"`) || !strings.Contains(written, `"method":"prompts/list"`) {
			t.Fatalf("legacy stdio requests = %q", written)
		}
	})
}

func TestProbe_SilentLegacyStdioServer(t *testing.T) {
	newSilentProcess := func() *fakeOwnedProcess {
		reader, writer := io.Pipe()
		return &fakeOwnedProcess{stdin: &closeBuffer{}, stdout: reader, stderr: io.NopCloser(strings.NewReader("")), onClose: func() { _ = writer.Close() }}
	}
	run := func(options Options) (Result, int) {
		starts := 0
		transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 4096, Starter: func(processSpec) (ownedProcess, error) {
			starts++
			if starts == 1 {
				return newSilentProcess(), nil
			}
			return newFakeOwnedProcess(string(probeRPCResult(2, `{"protocolVersion":"`+LegacyVersion+`","capabilities":{}}`)) + "\n"), nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return probeCarrier(context.Background(), transport, options, true), starts
	}

	options := testProbeOptions()
	options.HandshakeTimeout = 100 * time.Millisecond
	if result, starts := run(options); result.Error != nil || result.Era != EraLegacy || starts != 2 {
		t.Fatalf("stage timeout result/starts = %+v / %d", result, starts)
	}

	options.OverallTimeout = 20 * time.Millisecond
	if result, starts := run(options); result.Error == nil || result.Error.Kind != ErrorTimeout || starts != 1 {
		t.Fatalf("overall timeout result/starts = %+v / %d", result, starts)
	}
}

func TestProbe_FallbackSafetyTable(t *testing.T) {
	methodNotFound := int64(-32601)
	invalidParams := int64(-32602)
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
		{name: "stdio timeout", probeErr: &Error{Kind: ErrorTimeout, Stage: StageDiscover}, stdio: true, wantCalls: 2},
		{name: "stdio invalid params", probeErr: &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &invalidParams}, stdio: true, wantCalls: 2},
		{name: "stdio unsupported version", probeErr: &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &unsupported}, stdio: true, wantCalls: 1},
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
		{name: "wrong shape", body: probeRPCResult(1, `{"supportedVersions":["`+ModernVersion+`"],"capabilities":{}}`), kind: ErrorHandshake},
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

	transport := &scriptedCarrier{callContext: func(ctx context.Context, request wireRequest) ([]byte, wireMeta, error) {
		<-ctx.Done()
		return nil, wireMeta{}, &Error{Kind: ErrorTimeout, Stage: stageForMethod(request.Method), cause: ctx.Err()}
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
				result := `{"supportedVersions":["` + ModernVersion + `"],"capabilities":{"tools":{}},"resultType":"complete","ttlMs":1,"cacheScope":"private"}`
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

func TestProbe_HTTPLegacyJSONFallback(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			t.Errorf("forbidden HTTP method: %s", request.Method)
			return
		}
		var message jsonRPCRequest
		if err := json.NewDecoder(request.Body).Decode(&message); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		methods = append(methods, message.Method)
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		switch message.Method {
		case MethodDiscover:
			_, _ = writer.Write(probeRPCError(*message.ID, -32601))
		case MethodInitialize:
			_, _ = writer.Write(probeRPCResult(*message.ID, `{"protocolVersion":"`+LegacyVersion+`","capabilities":{"resources":{}}}`))
		case MethodInitialized:
			writer.WriteHeader(http.StatusAccepted)
		case MethodResourcesList:
			_, _ = writer.Write(probeRPCResult(*message.ID, `{"resources":[]}`))
		default:
			t.Errorf("forbidden RPC method: %s", message.Method)
		}
	}))
	defer server.Close()

	result := Probe(context.Background(), clients.Server{Transport: "http", URL: diag.NewSecret(server.URL)}, testProbeOptions())
	if result.Error != nil || result.Era != EraLegacy || len(result.Lists) != 1 {
		t.Fatalf("result = %+v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{MethodDiscover, MethodInitialize, MethodInitialized, MethodResourcesList}; !reflect.DeepEqual(methods, want) {
		t.Fatalf("methods = %v, want %v", methods, want)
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

func TestProbe_RealStdioModernAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		era        Era
		method     string
	}{
		{name: "modern", mode: "probe-modern", era: EraModern, method: MethodToolsList},
		{name: "legacy fresh process", mode: "probe-legacy", era: EraLegacy, method: MethodResourcesList},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := Probe(context.Background(), clients.Server{
				Transport: "stdio",
				Command:   os.Args[0],
				Args:      []diag.Secret{diag.NewSecret("-test.run=^TestProbeHelperProcess$")},
				Env: map[string]diag.Secret{
					helperModeEnv:           diag.NewSecret(tc.mode),
					"MCP_DOCTOR_TEST_VALUE": diag.NewSecret("configured"),
				},
				Cwd: t.TempDir(),
			}, testProbeOptions())
			if result.Error != nil || result.Era != tc.era || len(result.Lists) != 1 || result.Lists[0].Method != tc.method {
				t.Fatalf("real stdio result = %+v", result)
			}
		})
	}
}

func TestProbe_StdioInputAndEnvironmentSafety(t *testing.T) {
	options := testProbeOptions()
	for _, server := range []clients.Server{
		{Transport: "stdio", Command: os.Args[0], Env: map[string]diag.Secret{"": diag.NewSecret("value")}},
		{Transport: "stdio", Command: os.Args[0], Env: map[string]diag.Secret{"BAD=KEY": diag.NewSecret("value")}},
		{Transport: "stdio", Command: os.Args[0], Env: map[string]diag.Secret{"KEY": diag.NewSecret("bad\x00value")}},
	} {
		result := Probe(context.Background(), server, options)
		if result.Error == nil || result.Error.Kind != ErrorStart || result.Error.Stage != StageStart {
			t.Fatalf("unsafe environment accepted: %+v", result)
		}
	}

	environment := []string{"KEEP=one", "REPLACE=old"}
	environment = setEnvironment(environment, "REPLACE", "new")
	environment = setEnvironment(environment, "ADDED", "value")
	if got, want := environment, []string{"KEEP=one", "REPLACE=new", "ADDED=value"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("environment = %v, want %v", got, want)
	}
	if runtime.GOOS == "windows" {
		if got := setEnvironment([]string{"Path=old"}, "PATH", "new"); !reflect.DeepEqual(got, []string{"PATH=new"}) {
			t.Fatalf("case-insensitive environment = %v", got)
		}
	}
}

func TestProbe_DefaultsErrorMappingAndCleanupPrecedence(t *testing.T) {
	defaults := normalizedOptions(Options{})
	if defaults != DefaultOptions() {
		t.Fatalf("normalized defaults = %+v", defaults)
	}
	partial := normalizedOptions(Options{OverallTimeout: time.Second, MaxMessageBytes: 7})
	if partial.OverallTimeout != time.Second || partial.HandshakeTimeout != 10*time.Second || partial.ListTimeout != 5*time.Second || partial.MaxMessageBytes != 7 {
		t.Fatalf("normalized partial options = %+v", partial)
	}

	typed := &Error{Kind: ErrorAuth, Stage: StageDiscover}
	if got := asProbeError(typed, ErrorTransport, StageStart); got != typed {
		t.Fatalf("typed error not preserved: %p != %p", got, typed)
	}
	if got := asProbeError(context.DeadlineExceeded, ErrorTransport, StageDiscover); got.Kind != ErrorTimeout || got.Stage != StageDiscover {
		t.Fatalf("deadline mapping = %+v", got)
	}
	if got := asProbeError(errors.New("CANARY"), ErrorCleanup, StageCleanup); got.Kind != ErrorCleanup || strings.Contains(got.Error(), "CANARY") {
		t.Fatalf("safe generic mapping = %v", got)
	}

	cleanupFailure := &scriptedCarrier{
		call: func(request wireRequest) ([]byte, wireMeta, error) {
			return probeRPCResult(request.ID, `{"supportedVersions":["`+ModernVersion+`"],"capabilities":{},"resultType":"complete","ttlMs":1,"cacheScope":"private"}`), wireMeta{}, nil
		},
		closeErr: errors.New("CANARY-cleanup"),
	}
	result := probeCarrier(context.Background(), cleanupFailure, testProbeOptions(), false)
	if result.Error == nil || result.Error.Kind != ErrorCleanup || strings.Contains(result.Error.Error(), "CANARY") {
		t.Fatalf("cleanup result = %+v", result)
	}

	primaryFailure := &scriptedCarrier{
		call:     func(wireRequest) ([]byte, wireMeta, error) { return []byte(`{`), wireMeta{}, nil },
		closeErr: errors.New("cleanup"),
	}
	result = probeCarrier(context.Background(), primaryFailure, testProbeOptions(), false)
	if result.Error == nil || result.Error.Kind != ErrorMalformed || result.CleanupError == nil || result.CleanupError.Kind != ErrorCleanup {
		t.Fatalf("primary and cleanup failures were not both preserved: %+v", result)
	}

	listCalls := 0
	listAndCleanupFailure := &scriptedCarrier{
		call: func(request wireRequest) ([]byte, wireMeta, error) {
			listCalls++
			if listCalls == 1 {
				return probeRPCResult(request.ID, `{"supportedVersions":["`+ModernVersion+`"],"capabilities":{"tools":{}},"resultType":"complete","ttlMs":1,"cacheScope":"private"}`), wireMeta{}, nil
			}
			return []byte(`{`), wireMeta{}, nil
		},
		closeErr: errors.New("cleanup"),
	}
	result = probeCarrier(context.Background(), listAndCleanupFailure, testProbeOptions(), false)
	if result.Error != nil || len(result.Lists) != 1 || result.Lists[0].Error == nil || result.CleanupError == nil {
		t.Fatalf("list and cleanup failures were not both preserved: %+v", result)
	}
}

func TestProbe_SSEEventFilteringAndBounds(t *testing.T) {
	matching := probeRPCResult(7, `{"ok":true}`)
	body := []byte(": keepalive\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":6,\"result\":{}}\n\ndata: " + string(matching) + "\n\n")
	message, err := matchingSSEMessage(body, 7, 4096)
	if err != nil || !reflect.DeepEqual(message, matching) {
		t.Fatalf("matching SSE message = %s, %v", message, err)
	}
	if _, err := matchingSSEMessage([]byte("data: {bad}\n\n"), 7, 4096); err == nil {
		t.Fatal("malformed SSE data accepted")
	}
	if _, err := matchingSSEMessage([]byte("data: {}\n\n"), 7, 4096); err == nil {
		t.Fatal("SSE stream without matching response accepted")
	}
	if _, err := matchingSSEMessage([]byte("data: "+string(matching)+"\n\n"), 7, 8); !errors.Is(err, errHTTPBodyTooLarge) {
		t.Fatalf("oversized SSE error = %v", err)
	}
}

func assertFirstPage(t *testing.T, request wireRequest) {
	t.Helper()
	if strings.Contains(string(request.Params), "cursor") {
		t.Fatalf("second page requested: %s", request.Params)
	}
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
	mu              sync.Mutex
	call            func(wireRequest) ([]byte, wireMeta, error)
	callContext     func(context.Context, wireRequest) ([]byte, wireMeta, error)
	requests        []wireRequest
	notifications   []string
	closeCount      int
	restarts        int
	closeErr        error
	protocolVersion string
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
		var body []byte
		var meta wireMeta
		var err error
		if s.callContext != nil {
			body, meta, err = s.callContext(ctx, request)
		} else {
			body, meta, err = s.call(request)
		}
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
	return s.closeErr
}

func (s *scriptedCarrier) RestartLegacy() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restarts++
	return nil
}

func (s *scriptedCarrier) setProtocolVersion(version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.protocolVersion = version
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
