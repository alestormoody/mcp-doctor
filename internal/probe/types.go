// Package probe implements the consent-gated MCP protocol diagnostic core.
package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

const (
	ModernVersion = "2026-07-28"
	LegacyVersion = "2025-11-25"

	MethodDiscover      = "server/discover"
	MethodInitialize    = "initialize"
	MethodInitialized   = "notifications/initialized"
	MethodToolsList     = "tools/list"
	MethodResourcesList = "resources/list"
	MethodPromptsList   = "prompts/list"
)

// Era is the MCP lifecycle generation negotiated with a server.
type Era string

const (
	EraUnknown Era = "unknown"
	EraModern  Era = "modern"
	EraLegacy  Era = "legacy"
)

// Stage identifies the bounded operation that produced an outcome.
type Stage string

const (
	StageStart         Stage = "start"
	StageDiscover      Stage = "discover"
	StageInitialize    Stage = "initialize"
	StageInitialized   Stage = "initialized"
	StageToolsList     Stage = "tools-list"
	StageResourcesList Stage = "resources-list"
	StagePromptsList   Stage = "prompts-list"
	StageCleanup       Stage = "cleanup"
)

// ErrorKind is a safe, finite classification. It never contains remote text.
type ErrorKind string

const (
	ErrorStart     ErrorKind = "start"
	ErrorTransport ErrorKind = "transport"
	ErrorTimeout   ErrorKind = "timeout"
	ErrorMalformed ErrorKind = "malformed"
	ErrorHandshake ErrorKind = "handshake"
	ErrorRPC       ErrorKind = "rpc"
	ErrorAuth      ErrorKind = "authentication"
	ErrorCleanup   ErrorKind = "cleanup"
)

// ProbeError preserves only facts safe to render. cause is intentionally
// unexported and never included by Error.
type ProbeError struct {
	Kind         ErrorKind
	Stage        Stage
	RPCCode      *int64
	Authenticate bool
	cause        error
}

// Error returns a fixed diagnostic description without remote or configured values.
func (e *ProbeError) Error() string {
	if e == nil {
		return ""
	}
	message := fmt.Sprintf("protocol %s at %s", e.Kind, e.Stage)
	if e.RPCCode != nil {
		message += fmt.Sprintf(" (JSON-RPC code %d)", *e.RPCCode)
	}
	if e.Kind == ErrorAuth {
		if e.Authenticate {
			message += " (authentication challenge present)"
		} else {
			message += " (authentication challenge absent)"
		}
	}
	return message
}

// Capabilities is the subset of declared server capabilities this diagnostic probes.
type Capabilities struct {
	Tools     bool
	Resources bool
	Prompts   bool
}

// ListOutcome records only safe first-page facts. Item contents are discarded.
type ListOutcome struct {
	Method string
	Count  int
	More   bool
	Error  *ProbeError
}

// Result is the safe output of one authorized probe.
type Result struct {
	Era             Era
	ProtocolVersion string
	Capabilities    Capabilities
	Lists           []ListOutcome
	Error           *ProbeError
}

// Options bounds every stage and the overall probe.
type Options struct {
	OverallTimeout   time.Duration
	HandshakeTimeout time.Duration
	ListTimeout      time.Duration
	MaxMessageBytes  int64
}

// DefaultOptions returns the production bounds for one probe.
func DefaultOptions() Options {
	return Options{
		OverallTimeout:   30 * time.Second,
		HandshakeTimeout: 10 * time.Second,
		ListTimeout:      5 * time.Second,
		MaxMessageBytes:  1 << 20,
	}
}

// Safe fixed resolutions owned by the protocol package.
var resolutions = map[string]string{
	"MCP_PROT_001": "Check the configured executable, arguments and working directory, then try again.",
	"MCP_PROT_002": "Check that the selected server stays available for the protocol test.",
	"MCP_PROT_003": "Check the server for a hang, or retry with a longer test timeout.",
	"MCP_PROT_004": "Update or fix the server so it returns valid MCP JSON-RPC messages.",
	"MCP_PROT_005": "Use a server that supports a compatible MCP protocol version and handshake.",
	"MCP_PROT_006": "Check the server logs and fix the operation reported by the JSON-RPC code.",
	"MCP_AUTH_001": "Configure valid credentials for the selected endpoint and try again.",
	"MCP_PROC_001": "Stop the remaining server process tree before retrying the test.",
}

func resolutionFor(code string) (string, bool) {
	resolution, ok := resolutions[code]
	return resolution, ok
}

type wireRequest struct {
	ID     int64
	Method string
	Params json.RawMessage
}

type wireMeta struct {
	HTTPStatus   int
	Authenticate bool
	Session      bool
}

type carrier interface {
	Call(context.Context, wireRequest) ([]byte, wireMeta, error)
	Notify(context.Context, string, json.RawMessage) error
	Close() error
}
