package probe

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProbeTypes(t *testing.T) {
	rpcCode := int64(-32601)
	result := Result{
		Era:             EraModern,
		ProtocolVersion: ModernVersion,
		Capabilities:    Capabilities{Tools: true, Resources: true, Prompts: true},
		Lists: []ListOutcome{
			{Method: MethodToolsList, Count: 2, More: true},
			{Method: MethodResourcesList, Error: &Error{Kind: ErrorRPC, Stage: StageResourcesList, RPCCode: &rpcCode}},
		},
	}
	if result.Era != EraModern || result.ProtocolVersion != ModernVersion || len(result.Lists) != 2 {
		t.Fatalf("Result lost safe protocol facts: %+v", result)
	}
	if !result.Capabilities.Tools || !result.Capabilities.Resources || !result.Capabilities.Prompts {
		t.Fatalf("Capabilities = %+v", result.Capabilities)
	}

	opts := DefaultOptions()
	if opts.OverallTimeout != 30*time.Second || opts.HandshakeTimeout != 10*time.Second || opts.ListTimeout != 5*time.Second {
		t.Fatalf("DefaultOptions = %+v", opts)
	}
	if opts.MaxMessageBytes <= 0 {
		t.Errorf("MaxMessageBytes = %d", opts.MaxMessageBytes)
	}
	for _, code := range []string{"MCP_PROT_001", "MCP_PROT_002", "MCP_PROT_003", "MCP_PROT_004", "MCP_PROT_005", "MCP_PROT_006", "MCP_AUTH_001", "MCP_PROC_001"} {
		if resolution, ok := resolutionFor(code); !ok || resolution == "" {
			t.Errorf("resolutionFor(%q) = %q, %v", code, resolution, ok)
		}
	}
}

func TestProbeErrorRedaction(t *testing.T) {
	const canary = "CANARY-PROBE-SECRET"
	rpcCode := int64(-32000)
	cases := []*Error{
		{Kind: ErrorStart, Stage: StageStart, cause: errors.New(canary)},
		{Kind: ErrorTransport, Stage: StageDiscover, cause: fmt.Errorf("https://user:%s@example.test/private", canary)},
		{Kind: ErrorRPC, Stage: StageToolsList, RPCCode: &rpcCode, cause: errors.New(canary)},
		{Kind: ErrorAuth, Stage: StageDiscover, Authenticate: true, cause: errors.New(canary)},
	}
	for _, err := range cases {
		for _, rendered := range []string{err.Error(), fmt.Sprint(err)} {
			if strings.Contains(rendered, canary) {
				t.Errorf("Error leaked cause: %q", rendered)
			}
		}
	}
}

func TestProtocol_LegacyRequests(t *testing.T) {
	req := legacyInitializeRequest(7, "dev")
	if req.ID != 7 || req.Method != MethodInitialize {
		t.Fatalf("legacy request = %+v", req)
	}
	var params map[string]any
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params["protocolVersion"] != LegacyVersion {
		t.Errorf("protocolVersion = %v", params["protocolVersion"])
	}
	if _, ok := params["clientInfo"].(map[string]any); !ok {
		t.Errorf("clientInfo = %#v", params["clientInfo"])
	}
	if got := legacyInitializedNotification(); got != MethodInitialized {
		t.Errorf("initialized notification = %q", got)
	}

	body := `{"jsonrpc":"2.0","id":7,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{},"resources":{},"prompts":{}},"serverInfo":{"name":"mock","version":"1"}}}`
	version, caps, err := decodeHandshake(EraLegacy, 7, []byte(body), 4096)
	if err != nil || version != LegacyVersion || !caps.Tools || !caps.Resources || !caps.Prompts {
		t.Fatalf("decodeHandshake = %q, %+v, %v", version, caps, err)
	}
}

func TestProtocol_ModernRequests(t *testing.T) {
	req := modernDiscoverRequest(9, "dev")
	if req.ID != 9 || req.Method != MethodDiscover {
		t.Fatalf("modern request = %+v", req)
	}
	var params struct {
		Meta map[string]any `json:"_meta"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatal(err)
	}
	if params.Meta[metaProtocolVersion] != ModernVersion {
		t.Errorf("modern protocol meta = %v", params.Meta[metaProtocolVersion])
	}
	if _, ok := params.Meta[metaClientInfo].(map[string]any); !ok {
		t.Errorf("modern clientInfo meta = %#v", params.Meta[metaClientInfo])
	}
	if _, ok := params.Meta[metaClientCapabilities].(map[string]any); !ok {
		t.Errorf("modern clientCapabilities meta = %#v", params.Meta[metaClientCapabilities])
	}

	body := `{"jsonrpc":"2.0","id":9,"result":{"supportedVersions":["2027-01-01","2026-07-28"],"capabilities":{"tools":{},"resources":{}},"resultType":"complete","ttlMs":1000,"cacheScope":"private"}}`
	version, caps, err := decodeHandshake(EraModern, 9, []byte(body), 4096)
	if err != nil || version != ModernVersion || !caps.Tools || !caps.Resources || caps.Prompts {
		t.Fatalf("decodeHandshake = %q, %+v, %v", version, caps, err)
	}
}

func TestProtocol_Envelope(t *testing.T) {
	tests := []struct {
		name string
		body string
		kind ErrorKind
		code *int64
	}{
		{"malformed", `{`, ErrorMalformed, nil},
		{"wrong jsonrpc", `{"jsonrpc":"1.0","id":1,"result":{}}`, ErrorMalformed, nil},
		{"missing id", `{"jsonrpc":"2.0","result":{}}`, ErrorMalformed, nil},
		{"wrong id", `{"jsonrpc":"2.0","id":2,"result":{}}`, ErrorMalformed, nil},
		{"both result and error", `{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":-32000,"message":"CANARY"}}`, ErrorMalformed, nil},
		{"trailing value", `{"jsonrpc":"2.0","id":1,"result":{}} {}`, ErrorMalformed, nil},
		{"rpc error", `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"CANARY","data":"CANARY"}}`, ErrorRPC, int64ptr(-32601)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := decodeHandshake(EraLegacy, 1, []byte(tc.body), 4096)
			if err == nil || err.Kind != tc.kind {
				t.Fatalf("error = %+v, want kind %s", err, tc.kind)
			}
			if tc.code != nil && (err.RPCCode == nil || *err.RPCCode != *tc.code) {
				t.Errorf("RPCCode = %v, want %d", err.RPCCode, *tc.code)
			}
			if strings.Contains(err.Error(), "CANARY") {
				t.Errorf("error leaked remote content: %q", err)
			}
		})
	}

	_, _, err := decodeHandshake(EraLegacy, 1, []byte(strings.Repeat("x", 17)), 16)
	if err == nil || err.Kind != ErrorMalformed {
		t.Fatalf("oversized error = %+v", err)
	}
}

func TestProtocol_Bounds(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{}}}`)
	if _, _, err := decodeHandshake(EraLegacy, 1, body, int64(len(body)-1)); err == nil || err.Kind != ErrorMalformed {
		t.Fatalf("bounded handshake error = %+v", err)
	}
	if _, err := decodeList(EraLegacy, 1, MethodToolsList, []byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`), 8); err == nil || err.Kind != ErrorMalformed {
		t.Fatalf("bounded list error = %+v", err)
	}
}

func TestProtocol_HandshakeVersions(t *testing.T) {
	for _, tc := range []struct {
		name string
		era  Era
		body string
	}{
		{"legacy rejects modern", EraLegacy, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2026-07-28","capabilities":{}}}`},
		{"modern requires supported versions", EraModern, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2026-07-28","capabilities":{},"resultType":"complete","ttlMs":1,"cacheScope":"private"}}`},
		{"modern rejects legacy", EraModern, `{"jsonrpc":"2.0","id":1,"result":{"supportedVersions":["2025-11-25"],"capabilities":{},"resultType":"complete","ttlMs":1,"cacheScope":"private"}}`},
		{"modern requires result type", EraModern, `{"jsonrpc":"2.0","id":1,"result":{"supportedVersions":["2026-07-28"],"capabilities":{},"ttlMs":1,"cacheScope":"private"}}`},
		{"modern requires cache fields", EraModern, `{"jsonrpc":"2.0","id":1,"result":{"supportedVersions":["2026-07-28"],"capabilities":{},"resultType":"complete"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := decodeHandshake(tc.era, 1, []byte(tc.body), 4096)
			if err == nil || err.Kind != ErrorHandshake {
				t.Fatalf("error = %+v, want handshake", err)
			}
		})
	}
}

func TestProtocol_ModernTTL(t *testing.T) {
	for _, tc := range []struct {
		ttl  string
		want bool
	}{{"0", true}, {"1", true}, {"-1", false}, {"null", false}} {
		t.Run(tc.ttl, func(t *testing.T) {
			cache := `"resultType":"complete","ttlMs":` + tc.ttl + `,"cacheScope":"private"}}`
			_, _, err := decodeHandshake(EraModern, 1, []byte(`{"jsonrpc":"2.0","id":1,"result":{"supportedVersions":["2026-07-28"],"capabilities":{},`+cache), 4096)
			if (err == nil) != tc.want {
				t.Errorf("decodeHandshake error = %v, want accepted %t", err, tc.want)
			}
			_, err = decodeList(EraModern, 1, MethodToolsList, []byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[],`+cache), 4096)
			if (err == nil) != tc.want {
				t.Errorf("decodeList error = %v, want accepted %t", err, tc.want)
			}
		})
	}
}

func TestProtocol_List(t *testing.T) {
	for _, tc := range []struct {
		name, method, body string
		era                Era
		count              int
		more               bool
		wantKind           ErrorKind
	}{
		{"legacy tools", MethodToolsList, `{"jsonrpc":"2.0","id":4,"result":{"tools":[{"name":"CANARY"},{}],"nextCursor":"secret-cursor"}}`, EraLegacy, 2, true, ""},
		{"modern resources", MethodResourcesList, `{"jsonrpc":"2.0","id":4,"result":{"resources":[{"uri":"CANARY"}],"resultType":"complete","ttlMs":1000,"cacheScope":"private"}}`, EraModern, 1, false, ""},
		{"wrong field", MethodPromptsList, `{"jsonrpc":"2.0","id":4,"result":{"tools":[]}}`, EraLegacy, 0, false, ErrorMalformed},
		{"modern missing discriminator", MethodToolsList, `{"jsonrpc":"2.0","id":4,"result":{"tools":[],"ttlMs":1,"cacheScope":"private"}}`, EraModern, 0, false, ErrorMalformed},
		{"cursor presence only", MethodToolsList, `{"jsonrpc":"2.0","id":4,"result":{"tools":[],"nextCursor":""}}`, EraLegacy, 0, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, err := decodeList(tc.era, 4, tc.method, []byte(tc.body), 4096)
			if tc.wantKind != "" {
				if err == nil || err.Kind != tc.wantKind {
					t.Fatalf("error = %+v, want %s", err, tc.wantKind)
				}
				return
			}
			if err != nil || outcome.Count != tc.count || outcome.More != tc.more || outcome.Method != tc.method {
				t.Fatalf("decodeList = %+v, %v", outcome, err)
			}
			if strings.Contains(strings.Join([]string{outcome.Method, errString(outcome.Error)}, " "), "CANARY") {
				t.Fatal("list outcome retained item content")
			}
		})
	}

	req := listRequest(EraModern, 11, MethodToolsList, "dev")
	if req.Method != MethodToolsList {
		t.Fatalf("list request = %+v", req)
	}
	if !strings.Contains(string(req.Params), metaProtocolVersion) || strings.Contains(string(req.Params), "cursor") {
		t.Errorf("modern first-page params = %s", req.Params)
	}
}

func TestProtocol_Fallback(t *testing.T) {
	methodNotFound := int64(-32601)
	invalidParams := int64(-32602)
	headerMismatch := int64(-32020)
	missingCapability := int64(-32021)
	unsupportedVersion := int64(-32022)
	tests := []struct {
		name   string
		err    *Error
		status int
		want   bool
	}{
		{"method not found", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &methodNotFound}, 0, true},
		{"other legacy code", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &invalidParams}, 0, true},
		{"other legacy code with HTTP 400", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &invalidParams}, 400, true},
		{"rate limit with code", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &invalidParams}, 429, false},
		{"header mismatch", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &headerMismatch}, 400, false},
		{"missing client capability", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &missingCapability}, 400, false},
		{"clear HTTP legacy", &Error{Kind: ErrorHandshake, Stage: StageDiscover}, 404, true},
		{"other legacy HTTP client error", &Error{Kind: ErrorHandshake, Stage: StageDiscover}, 400, true},
		{"method not allowed", &Error{Kind: ErrorHandshake, Stage: StageDiscover}, 405, true},
		{"request timeout", &Error{Kind: ErrorHandshake, Stage: StageDiscover}, 408, false},
		{"rate limit", &Error{Kind: ErrorHandshake, Stage: StageDiscover}, 429, false},
		{"unsupported modern version", &Error{Kind: ErrorRPC, Stage: StageDiscover, RPCCode: &unsupportedVersion}, 0, false},
		{"auth", &Error{Kind: ErrorAuth, Stage: StageDiscover}, 401, false},
		{"forbidden", &Error{Kind: ErrorAuth, Stage: StageDiscover}, 403, false},
		{"timeout", &Error{Kind: ErrorTimeout, Stage: StageDiscover}, 0, false},
		{"transport", &Error{Kind: ErrorTransport, Stage: StageDiscover}, 0, false},
		{"server error", &Error{Kind: ErrorTransport, Stage: StageDiscover}, 500, false},
		{"redirect", &Error{Kind: ErrorTransport, Stage: StageDiscover}, 302, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowsLegacyFallback(tc.err, tc.status); got != tc.want {
				t.Errorf("allowsLegacyFallback = %v, want %v", got, tc.want)
			}
		})
	}
}

func int64ptr(value int64) *int64 { return &value }

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
