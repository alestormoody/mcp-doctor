package probe

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
)

const probeClientVersion = "dev"

type legacyRestarter interface {
	RestartLegacy() error
}

type protocolVersionSetter interface {
	setProtocolVersion(string)
}

// Probe performs one already-authorized diagnostic probe of server. It neither
// discovers configuration nor obtains consent, and it never invokes server
// functionality or follows list cursors.
func Probe(ctx context.Context, server clients.Server, options Options) Result {
	options = normalizedOptions(options)
	var (
		transport carrier
		stdio     bool
		probeErr  *Error
	)
	switch server.Transport {
	case "stdio":
		stdio = true
		transport, probeErr = openStdio(server, options)
	case "http":
		transport, probeErr = newHTTPCarrier(server.URL, server.Headers, options.MaxMessageBytes)
	default:
		probeErr = &Error{Kind: ErrorTransport, Stage: StageStart}
	}
	if probeErr != nil {
		return Result{Error: probeErr}
	}
	return probeCarrier(ctx, transport, options, stdio)
}

func openStdio(server clients.Server, options Options) (carrier, *Error) {
	args := make([]string, len(server.Args))
	for index, argument := range server.Args {
		args[index] = argument.Reveal()
	}
	environment := os.Environ()
	keys := make([]string, 0, len(server.Env))
	for key := range server.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(server.Env[key].Reveal(), '\x00') {
			return nil, &Error{Kind: ErrorStart, Stage: StageStart}
		}
		environment = setEnvironment(environment, key, server.Env[key].Reveal())
	}
	transport, err := newStdioCarrier(stdioConfig{
		Spec: processSpec{
			Command: server.Command,
			Args:    args,
			Env:     environment,
			Dir:     server.Cwd,
		},
		MaxBytes: options.MaxMessageBytes,
	})
	if err == nil {
		return transport, nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return nil, typed
	}
	return nil, &Error{Kind: ErrorStart, Stage: StageStart, cause: err}
}

func setEnvironment(environment []string, key, value string) []string {
	prefix := key + "="
	for index, entry := range environment {
		matches := strings.HasPrefix(entry, prefix)
		if runtime.GOOS == "windows" {
			separator := strings.IndexByte(entry, '=')
			matches = separator >= 0 && strings.EqualFold(entry[:separator], key)
		}
		if matches {
			environment[index] = prefix + value
			return environment
		}
	}
	return append(environment, prefix+value)
}

func probeCarrier(parent context.Context, transport carrier, options Options, stdio bool) (result Result) {
	options = normalizedOptions(options)
	ctx, cancel := context.WithTimeout(parent, options.OverallTimeout)
	defer cancel()
	defer func() {
		if err := transport.Close(); err != nil {
			cleanupErr := asProbeError(err, ErrorCleanup, StageCleanup)
			if result.Error == nil && !hasListError(result.Lists) {
				result.Error = cleanupErr
			} else {
				result.CleanupError = cleanupErr
			}
		}
	}()

	nextID := int64(1)
	modernBody, modernMeta, modernErr := callStage(ctx, transport, modernDiscoverRequest(nextID, probeClientVersion), options.HandshakeTimeout)
	if modernErr == nil {
		version, capabilities, decodeErr := decodeHandshake(EraModern, nextID, modernBody, options.MaxMessageBytes)
		if decodeErr == nil {
			result.Era = EraModern
			result.ProtocolVersion = version
			result.Capabilities = capabilities
			result.Lists = probeLists(ctx, transport, EraModern, capabilities, &nextID, options)
			return result
		}
		modernErr = decodeErr
	}

	if !shouldFallback(ctx, modernErr, modernMeta, stdio) {
		result.Error = modernErr
		return result
	}
	if stdio {
		restarter, ok := transport.(legacyRestarter)
		if !ok {
			result.Error = &Error{Kind: ErrorCleanup, Stage: StageCleanup}
			return result
		}
		if err := restarter.RestartLegacy(); err != nil {
			result.Error = asProbeError(err, ErrorCleanup, StageCleanup)
			return result
		}
	}

	nextID++
	legacyBody, _, legacyErr := callStage(ctx, transport, legacyInitializeRequest(nextID, probeClientVersion), options.HandshakeTimeout)
	if legacyErr != nil {
		result.Error = legacyErr
		return result
	}
	version, capabilities, decodeErr := decodeHandshake(EraLegacy, nextID, legacyBody, options.MaxMessageBytes)
	if decodeErr != nil {
		result.Error = decodeErr
		return result
	}
	if setter, ok := transport.(protocolVersionSetter); ok {
		setter.setProtocolVersion(version)
	}
	notifyCtx, notifyCancel := context.WithTimeout(ctx, options.HandshakeTimeout)
	notifyErr := transport.Notify(notifyCtx, legacyInitializedNotification(), []byte(`{}`))
	notifyCancel()
	if notifyErr != nil {
		result.Error = asProbeError(notifyErr, ErrorTransport, StageInitialized)
		return result
	}
	result.Era = EraLegacy
	result.ProtocolVersion = version
	result.Capabilities = capabilities
	result.Lists = probeLists(ctx, transport, EraLegacy, capabilities, &nextID, options)
	return result
}

func hasListError(lists []ListOutcome) bool {
	for _, list := range lists {
		if list.Error != nil {
			return true
		}
	}
	return false
}

func probeLists(ctx context.Context, transport carrier, era Era, capabilities Capabilities, nextID *int64, options Options) []ListOutcome {
	methods := make([]string, 0, 3)
	if capabilities.Tools {
		methods = append(methods, MethodToolsList)
	}
	if capabilities.Resources {
		methods = append(methods, MethodResourcesList)
	}
	if capabilities.Prompts {
		methods = append(methods, MethodPromptsList)
	}
	outcomes := make([]ListOutcome, 0, len(methods))
	for _, method := range methods {
		(*nextID)++
		body, _, callErr := callStage(ctx, transport, listRequest(era, *nextID, method, probeClientVersion), options.ListTimeout)
		if callErr != nil {
			outcomes = append(outcomes, ListOutcome{Method: method, Error: callErr})
			continue
		}
		outcome, _ := decodeList(era, *nextID, method, body, options.MaxMessageBytes)
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

func callStage(ctx context.Context, transport carrier, request wireRequest, timeout time.Duration) ([]byte, wireMeta, *Error) {
	stageCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, meta, err := transport.Call(stageCtx, request)
	if err == nil {
		return body, meta, nil
	}
	return nil, meta, asProbeError(err, ErrorTransport, stageForMethod(request.Method))
}

func asProbeError(err error, kind ErrorKind, stage Stage) *Error {
	var typed *Error
	if errors.As(err, &typed) {
		return typed
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		kind = ErrorTimeout
	}
	return &Error{Kind: kind, Stage: stage, cause: err}
}

func shouldFallback(ctx context.Context, probeErr *Error, meta wireMeta, stdio bool) bool {
	if stdio {
		if probeErr == nil || probeErr.Stage != StageDiscover {
			return false
		}
		if probeErr.Kind == ErrorTransport {
			return true
		}
		// A silent server may be legacy; a cancelled or expired probe must stop.
		if probeErr.Kind == ErrorTimeout {
			return ctx.Err() == nil
		}
	}
	return allowsLegacyFallback(probeErr, meta.HTTPStatus)
}

func normalizedOptions(options Options) Options {
	defaults := DefaultOptions()
	if options.OverallTimeout <= 0 {
		options.OverallTimeout = defaults.OverallTimeout
	}
	if options.HandshakeTimeout <= 0 {
		options.HandshakeTimeout = defaults.HandshakeTimeout
	}
	if options.ListTimeout <= 0 {
		options.ListTimeout = defaults.ListTimeout
	}
	if options.MaxMessageBytes <= 0 {
		options.MaxMessageBytes = defaults.MaxMessageBytes
	}
	return options
}
