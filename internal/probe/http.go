package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/diag"
)

const httpCloseTimeout = time.Second

var (
	errHTTPBodyTooLarge = errors.New("HTTP response exceeds configured bound")
	errRedirectOrigin   = errors.New("redirect target has a different origin")
	errRedirectLimit    = errors.New("redirect limit exceeded")
	errRedirectMethod   = errors.New("redirect changed request method")
)

type httpCarrier struct {
	endpoint *url.URL
	origin   httpOrigin
	client   *http.Client
	maxBytes int64

	mu              sync.RWMutex
	sessionID       string
	protocolVersion string
}

type httpOrigin struct {
	scheme string
	host   string
	port   string
}

type secretRoundTripper struct {
	base    http.RoundTripper
	origin  httpOrigin
	headers map[string]diag.Secret
}

// newHTTPCarrier creates a client scoped to one authorized endpoint probe.
// Configured header values stay wrapped until an exact-origin request is sent.
func newHTTPCarrier(endpoint diag.Secret, headers map[string]diag.Secret, maxMessageBytes int64) (*httpCarrier, *Error) {
	parsed, err := url.Parse(endpoint.Reveal())
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, &Error{Kind: ErrorTransport, Stage: StageStart, cause: err}
	}
	if maxMessageBytes <= 0 {
		return nil, &Error{Kind: ErrorMalformed, Stage: StageStart}
	}
	origin := originOf(parsed)
	base := cloneDefaultTransport()
	roundTripper := &secretRoundTripper{base: base, origin: origin, headers: cloneSecrets(headers)}
	client := &http.Client{
		Transport: roundTripper,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > 3 {
				return errRedirectLimit
			}
			if len(via) == 0 || request.Method != via[0].Method {
				return errRedirectMethod
			}
			if originOf(request.URL) != origin {
				return errRedirectOrigin
			}
			return nil
		},
	}
	return &httpCarrier{endpoint: cloneURL(parsed), origin: origin, client: client, maxBytes: maxMessageBytes}, nil
}

func cloneDefaultTransport() http.RoundTripper {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		return transport.Clone()
	}
	return http.DefaultTransport
}

func cloneSecrets(source map[string]diag.Secret) map[string]diag.Secret {
	if len(source) == 0 {
		return nil
	}
	result := make(map[string]diag.Secret, len(source))
	for name, value := range source {
		result[name] = value
	}
	return result
}

func cloneURL(source *url.URL) *url.URL {
	clonedURL := *source
	return &clonedURL
}

func originOf(target *url.URL) httpOrigin {
	port := target.Port()
	if port == "" {
		switch strings.ToLower(target.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return httpOrigin{scheme: strings.ToLower(target.Scheme), host: strings.ToLower(target.Hostname()), port: port}
}

func (transport *secretRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	clonedRequest := request.Clone(request.Context())
	clonedRequest.Header = request.Header.Clone()
	if originOf(clonedRequest.URL) == transport.origin {
		for name, value := range transport.headers {
			clonedRequest.Header.Set(name, value.Reveal())
		}
	}
	return transport.base.RoundTrip(clonedRequest)
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (h *httpCarrier) Call(ctx context.Context, request wireRequest) ([]byte, wireMeta, error) {
	id := request.ID
	payload, err := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", ID: &id, Method: request.Method, Params: request.Params})
	if err != nil {
		return nil, wireMeta{}, &Error{Kind: ErrorMalformed, Stage: stageForHTTPMethod(request.Method), cause: err}
	}
	response, meta, probeErr := h.send(ctx, http.MethodPost, request.Method, payload)
	if probeErr != nil {
		return nil, meta, probeErr
	}
	defer func() { _ = response.Body.Close() }()
	body, probeErr := h.readResponse(response, request.ID, stageForHTTPMethod(request.Method))
	if probeErr != nil {
		return nil, meta, probeErr
	}
	return body, meta, nil
}

func (h *httpCarrier) Notify(ctx context.Context, method string, params json.RawMessage) error {
	payload, err := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return &Error{Kind: ErrorMalformed, Stage: stageForHTTPMethod(method), cause: err}
	}
	response, _, probeErr := h.send(ctx, http.MethodPost, method, payload)
	if probeErr != nil {
		return probeErr
	}
	defer func() { _ = response.Body.Close() }()
	// Notifications have no response envelope. Drain only within the same bound
	// so a peer cannot turn notification acknowledgement into an unbounded read.
	_, err = readBounded(response.Body, h.maxBytes)
	if err != nil {
		return &Error{Kind: ErrorMalformed, Stage: stageForHTTPMethod(method), cause: err}
	}
	return nil
}

// Close attempts the legacy session deletion once and deliberately treats it as
// best-effort cleanup. Protocol orchestration remains responsible for process cleanup.
func (h *httpCarrier) Close() error {
	session := h.session()
	if session == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpCloseTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, h.endpoint.String(), nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Mcp-Session-Id", session)
	if version := h.version(); version != "" {
		request.Header.Set("MCP-Protocol-Version", version)
	}
	response, err := h.client.Do(request)
	if err == nil {
		_ = response.Body.Close()
	}
	return nil
}

func (h *httpCarrier) send(ctx context.Context, httpMethod, rpcMethod string, payload []byte) (*http.Response, wireMeta, *Error) {
	stage := stageForHTTPMethod(rpcMethod)
	request, err := http.NewRequestWithContext(ctx, httpMethod, h.endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, wireMeta{}, &Error{Kind: ErrorTransport, Stage: stage, cause: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if version := h.version(); version != "" {
		request.Header.Set("MCP-Protocol-Version", version)
	} else if isModernRequest(rpcMethod, payload) {
		request.Header.Set("MCP-Protocol-Version", ModernVersion)
	}
	if isModernRequest(rpcMethod, payload) {
		request.Header.Set("Mcp-Method", rpcMethod)
	}
	if session := h.session(); session != "" {
		request.Header.Set("Mcp-Session-Id", session)
	}

	response, err := h.client.Do(request)
	if err != nil {
		kind := ErrorTransport
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			kind = ErrorTimeout
		}
		return nil, wireMeta{}, &Error{Kind: kind, Stage: stage, cause: err}
	}
	meta := wireMeta{HTTPStatus: response.StatusCode}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		meta.Authenticate = response.Header.Get("WWW-Authenticate") != ""
		_ = response.Body.Close()
		return nil, meta, &Error{Kind: ErrorAuth, Stage: stage, Authenticate: meta.Authenticate}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < 400 || response.StatusCode >= 500 {
			return nil, meta, &Error{Kind: ErrorTransport, Stage: stage}
		}
		// An unreadable body carries no evidence beyond the HTTP status.
		body, _ := readBounded(response.Body, h.maxBytes)
		if code := rpcErrorCode(body); code != nil {
			return nil, meta, &Error{Kind: ErrorRPC, Stage: stage, RPCCode: code}
		}
		return nil, meta, &Error{Kind: ErrorHandshake, Stage: stage}
	}
	if session := response.Header.Get("Mcp-Session-Id"); rpcMethod == MethodInitialize && session != "" {
		h.setSession(session)
		meta.Session = true
	}
	return response, meta, nil
}

func (h *httpCarrier) readResponse(response *http.Response, expectedID int64, stage Stage) ([]byte, *Error) {
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return nil, &Error{Kind: ErrorMalformed, Stage: stage, cause: err}
	}
	switch strings.ToLower(mediaType) {
	case "application/json":
		body, err := readBounded(response.Body, h.maxBytes)
		if err != nil {
			return nil, httpBodyError(stage, err)
		}
		return body, nil
	case "text/event-stream":
		message, err := readMatchingSSEMessage(response.Body, expectedID, h.maxBytes)
		if err != nil {
			return nil, httpBodyError(stage, err)
		}
		return message, nil
	default:
		return nil, &Error{Kind: ErrorMalformed, Stage: stage}
	}
}

// rpcErrorCode extracts the code of a JSON-RPC error sent with an HTTP error
// status. The id is optional there, so decodeEnvelope is too strict.
func rpcErrorCode(body []byte) *int64 {
	var envelope struct {
		JSONRPC string `json:"jsonrpc"`
		Error   struct {
			Code *int64 `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil || envelope.JSONRPC != "2.0" {
		return nil
	}
	return envelope.Error.Code
}

func httpBodyError(stage Stage, err error) *Error {
	kind := ErrorMalformed
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		kind = ErrorTimeout
	}
	return &Error{Kind: kind, Stage: stage, cause: err}
}

func readBounded(reader io.Reader, maxBytes int64) ([]byte, error) {
	limited := io.LimitReader(reader, maxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, errHTTPBodyTooLarge
	}
	return body, nil
}

func matchingSSEMessage(body []byte, expectedID int64, maxBytes int64) ([]byte, error) {
	return readMatchingSSEMessage(bytes.NewReader(body), expectedID, maxBytes)
}

func readMatchingSSEMessage(reader io.Reader, expectedID int64, maxBytes int64) ([]byte, error) {
	buffered := bufio.NewReaderSize(reader, 4096)
	var consumed int64
	var data strings.Builder
	flush := func() ([]byte, bool, error) {
		if data.Len() == 0 {
			return nil, false, nil
		}
		message := []byte(data.String())
		data.Reset()
		if int64(len(message)) > maxBytes {
			return nil, false, errHTTPBodyTooLarge
		}
		var envelope struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(message, &envelope); err != nil {
			return nil, false, err
		}
		if len(envelope.ID) == 0 {
			return nil, false, nil
		}
		var id int64
		if err := json.Unmarshal(envelope.ID, &id); err != nil {
			return nil, false, err
		}
		return message, id == expectedID, nil
	}
	for {
		lineBytes, readErr := readBoundedLine(buffered, maxBytes)
		consumed += int64(len(lineBytes))
		if consumed > maxBytes {
			return nil, errHTTPBodyTooLarge
		}
		line := strings.TrimSuffix(strings.TrimSuffix(string(lineBytes), "\n"), "\r")
		if line == "" {
			message, matched, err := flush()
			if err != nil {
				return nil, err
			}
			if matched {
				return message, nil
			}
		} else if !strings.HasPrefix(line, ":") && strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			if int64(data.Len()) > maxBytes {
				return nil, errHTTPBodyTooLarge
			}
		}
		if readErr != nil {
			if errors.Is(readErr, errStdioLimit) {
				return nil, errHTTPBodyTooLarge
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	if message, matched, err := flush(); err != nil {
		return nil, err
	} else if matched {
		return message, nil
	}
	return nil, io.ErrUnexpectedEOF
}

func stageForHTTPMethod(method string) Stage {
	switch method {
	case MethodDiscover:
		return StageDiscover
	case MethodInitialize:
		return StageInitialize
	case MethodInitialized:
		return StageInitialized
	case MethodToolsList:
		return StageToolsList
	case MethodResourcesList:
		return StageResourcesList
	case MethodPromptsList:
		return StagePromptsList
	default:
		return StageStart
	}
}

func isModernRequest(method string, payload []byte) bool {
	if method == MethodDiscover {
		return true
	}
	return bytes.Contains(payload, []byte(strconv.Quote(ModernVersion)))
}

func (h *httpCarrier) session() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessionID
}

func (h *httpCarrier) setSession(session string) {
	h.mu.Lock()
	h.sessionID = session
	h.mu.Unlock()
}

func (h *httpCarrier) version() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.protocolVersion
}

func (h *httpCarrier) setProtocolVersion(version string) {
	h.mu.Lock()
	h.protocolVersion = version
	h.mu.Unlock()
}

var _ carrier = (*httpCarrier)(nil)
var _ http.RoundTripper = (*secretRoundTripper)(nil)
