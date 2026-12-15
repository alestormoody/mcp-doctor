package probe

import (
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
			{Method: MethodResourcesList, Error: &ProbeError{Kind: ErrorRPC, Stage: StageResourcesList, RPCCode: &rpcCode}},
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
	cases := []*ProbeError{
		{Kind: ErrorStart, Stage: StageStart, cause: errors.New(canary)},
		{Kind: ErrorTransport, Stage: StageDiscover, cause: fmt.Errorf("https://user:%s@example.test/private", canary)},
		{Kind: ErrorRPC, Stage: StageToolsList, RPCCode: &rpcCode, cause: errors.New(canary)},
		{Kind: ErrorAuth, Stage: StageDiscover, Authenticate: true, cause: errors.New(canary)},
	}
	for _, err := range cases {
		for _, rendered := range []string{err.Error(), fmt.Sprint(err)} {
			if strings.Contains(rendered, canary) {
				t.Errorf("ProbeError leaked cause: %q", rendered)
			}
		}
	}
}
