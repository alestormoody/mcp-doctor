package probe

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
)

const (
	metaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	metaClientInfo         = "io.modelcontextprotocol/clientInfo"
	metaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
)

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func legacyInitializeRequest(id int64, version string) wireRequest {
	params, _ := json.Marshal(struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ClientInfo      clientInfo     `json:"clientInfo"`
	}{
		ProtocolVersion: LegacyVersion,
		Capabilities:    map[string]any{},
		ClientInfo:      clientInfo{Name: "mcp-doctor", Version: version},
	})
	return wireRequest{ID: id, Method: MethodInitialize, Params: params}
}

func legacyInitializedNotification() string { return MethodInitialized }

func modernDiscoverRequest(id int64, version string) wireRequest {
	return wireRequest{ID: id, Method: MethodDiscover, Params: modernParams(version)}
}

func listRequest(era Era, id int64, method, version string) wireRequest {
	params := json.RawMessage(`{}`)
	if era == EraModern {
		params = modernParams(version)
	}
	return wireRequest{ID: id, Method: method, Params: params}
}

func modernParams(version string) json.RawMessage {
	params, _ := json.Marshal(struct {
		Meta map[string]any `json:"_meta"`
	}{Meta: map[string]any{
		metaProtocolVersion:    ModernVersion,
		metaClientInfo:         clientInfo{Name: "mcp-doctor", Version: version},
		metaClientCapabilities: map[string]any{},
	}})
	return params
}

type responseEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func decodeEnvelope(stage Stage, expectedID int64, body []byte, maxBytes int64) (json.RawMessage, *Error) {
	malformed := func() (json.RawMessage, *Error) {
		return nil, &Error{Kind: ErrorMalformed, Stage: stage}
	}
	if maxBytes < 0 || int64(len(body)) > maxBytes {
		return malformed()
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var envelope responseEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return malformed()
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return malformed()
	}
	if envelope.JSONRPC != "2.0" || len(envelope.ID) == 0 {
		return malformed()
	}
	var id json.Number
	if err := json.Unmarshal(envelope.ID, &id); err != nil {
		return malformed()
	}
	parsedID, err := id.Int64()
	if err != nil || parsedID != expectedID {
		return malformed()
	}
	hasResult := len(envelope.Result) != 0
	hasError := len(envelope.Error) != 0
	if hasResult == hasError {
		return malformed()
	}
	if hasError {
		var remote struct {
			Code json.Number `json:"code"`
		}
		if err := json.Unmarshal(envelope.Error, &remote); err != nil {
			return malformed()
		}
		code, err := remote.Code.Int64()
		if err != nil {
			return malformed()
		}
		return nil, &Error{Kind: ErrorRPC, Stage: stage, RPCCode: &code}
	}
	return envelope.Result, nil
}

func decodeHandshake(era Era, expectedID int64, body []byte, maxBytes int64) (string, Capabilities, *Error) {
	stage := StageInitialize
	if era == EraModern {
		stage = StageDiscover
	}
	result, envelopeErr := decodeEnvelope(stage, expectedID, body, maxBytes)
	if envelopeErr != nil {
		return "", Capabilities{}, envelopeErr
	}
	var handshake struct {
		ProtocolVersion   string          `json:"protocolVersion"`
		SupportedVersions []string        `json:"supportedVersions"`
		Capabilities      json.RawMessage `json:"capabilities"`
		ResultType        string          `json:"resultType"`
		TTLMillis         *int64          `json:"ttlMs"`
		CacheScope        string          `json:"cacheScope"`
	}
	if err := json.Unmarshal(result, &handshake); err != nil {
		return "", Capabilities{}, &Error{Kind: ErrorHandshake, Stage: stage}
	}
	version, compatible := LegacyVersion, handshake.ProtocolVersion == LegacyVersion
	if era == EraModern {
		version, compatible = ModernVersion, slices.Contains(handshake.SupportedVersions, ModernVersion)
	}
	if !compatible {
		return "", Capabilities{}, &Error{Kind: ErrorHandshake, Stage: stage}
	}
	capabilities, ok := decodeCapabilities(handshake.Capabilities)
	if !ok {
		return "", Capabilities{}, &Error{Kind: ErrorHandshake, Stage: stage}
	}
	if era == EraModern && (handshake.ResultType != "complete" || handshake.TTLMillis == nil || *handshake.TTLMillis < 0 || handshake.CacheScope == "") {
		return "", Capabilities{}, &Error{Kind: ErrorHandshake, Stage: stage}
	}
	return version, capabilities, nil
}

func decodeCapabilities(raw json.RawMessage) (Capabilities, bool) {
	if len(raw) == 0 {
		return Capabilities{}, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Capabilities{}, false
	}
	tools, valid := declaredCapability(fields, "tools")
	if !valid {
		return Capabilities{}, false
	}
	resources, valid := declaredCapability(fields, "resources")
	if !valid {
		return Capabilities{}, false
	}
	prompts, valid := declaredCapability(fields, "prompts")
	if !valid {
		return Capabilities{}, false
	}
	return Capabilities{Tools: tools, Resources: resources, Prompts: prompts}, true
}

func declaredCapability(fields map[string]json.RawMessage, name string) (bool, bool) {
	raw, present := fields[name]
	if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, true
	}
	var capability map[string]json.RawMessage
	if err := json.Unmarshal(raw, &capability); err != nil || capability == nil {
		return false, false
	}
	return true, true
}

func decodeList(era Era, expectedID int64, method string, body []byte, maxBytes int64) (ListOutcome, *Error) {
	stage, field, ok := listShape(method)
	if !ok {
		err := &Error{Kind: ErrorMalformed, Stage: stage}
		return ListOutcome{Method: method, Error: err}, err
	}
	result, envelopeErr := decodeEnvelope(stage, expectedID, body, maxBytes)
	if envelopeErr != nil {
		return ListOutcome{Method: method, Error: envelopeErr}, envelopeErr
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(result, &fields); err != nil || fields == nil {
		probeErr := &Error{Kind: ErrorMalformed, Stage: stage}
		return ListOutcome{Method: method, Error: probeErr}, probeErr
	}
	itemsRaw, present := fields[field]
	var items []json.RawMessage
	if !present || json.Unmarshal(itemsRaw, &items) != nil || items == nil {
		probeErr := &Error{Kind: ErrorMalformed, Stage: stage}
		return ListOutcome{Method: method, Error: probeErr}, probeErr
	}
	if era == EraModern && !validModernResult(fields) {
		probeErr := &Error{Kind: ErrorMalformed, Stage: stage}
		return ListOutcome{Method: method, Error: probeErr}, probeErr
	}
	_, more := fields["nextCursor"]
	return ListOutcome{Method: method, Count: len(items), More: more}, nil
}

func validModernResult(fields map[string]json.RawMessage) bool {
	var resultType, cacheScope string
	var ttl *int64
	if json.Unmarshal(fields["resultType"], &resultType) != nil || resultType != "complete" {
		return false
	}
	if json.Unmarshal(fields["ttlMs"], &ttl) != nil || ttl == nil || *ttl < 0 {
		return false
	}
	return json.Unmarshal(fields["cacheScope"], &cacheScope) == nil && cacheScope != ""
}

func listShape(method string) (Stage, string, bool) {
	switch method {
	case MethodToolsList:
		return StageToolsList, "tools", true
	case MethodResourcesList:
		return StageResourcesList, "resources", true
	case MethodPromptsList:
		return StagePromptsList, "prompts", true
	default:
		return StageDiscover, "", false
	}
}

func allowsLegacyFallback(probeErr *Error, httpStatus int) bool {
	if probeErr == nil || probeErr.Stage != StageDiscover {
		return false
	}
	legacyStatus := httpStatus == 400 || httpStatus == 404 || httpStatus == 405
	if probeErr.Kind == ErrorRPC && probeErr.RPCCode != nil {
		return !isModernErrorCode(*probeErr.RPCCode) && (legacyStatus || httpStatus < 300)
	}
	return probeErr.Kind == ErrorHandshake && legacyStatus
}

// isModernErrorCode reports errors that only a modern server returns. Legacy
// servers answer an unknown pre-initialize request with any other code.
func isModernErrorCode(code int64) bool {
	switch code {
	case -32020, -32021, -32022: // Header mismatch, missing client capability, unsupported version.
		return true
	default:
		return false
	}
}
