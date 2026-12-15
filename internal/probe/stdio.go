package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

var (
	errStdioLimit   = errors.New("stdio message limit exceeded")
	errStdioID      = errors.New("stdio response id mismatch")
	errStdioRestart = errors.New("stdio legacy restart already used")
)

type stdioConfig struct {
	Spec     processSpec
	MaxBytes int64
	Starter  processStarter
}

type stdioCarrier struct {
	mu          sync.Mutex
	config      stdioConfig
	process     ownedProcess
	reader      *bufio.Reader
	closed      bool
	processDone bool
	processErr  error
	restarted   bool
}

func newStdioCarrier(config stdioConfig) (*stdioCarrier, error) {
	if config.Starter == nil {
		config.Starter = startProcess
	}
	if config.MaxBytes <= 0 {
		config.MaxBytes = DefaultOptions().MaxMessageBytes
	}
	transport := &stdioCarrier{config: config}
	process, err := config.Starter(config.Spec)
	if err != nil {
		var cleanupErr *processCleanupError
		if errors.As(err, &cleanupErr) {
			return nil, &Error{Kind: ErrorCleanup, Stage: StageCleanup, cause: cleanupErr}
		}
		return nil, &Error{Kind: ErrorStart, Stage: StageStart, cause: err}
	}
	transport.attach(process)
	return transport, nil
}

func (s *stdioCarrier) Call(ctx context.Context, request wireRequest) ([]byte, wireMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stage := stageForMethod(request.Method)
	if err := s.ready(stage); err != nil {
		return nil, wireMeta{}, err
	}
	payload, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      int64           `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{JSONRPC: "2.0", ID: request.ID, Method: request.Method, Params: request.Params})
	if err != nil || int64(len(payload)+1) > s.config.MaxBytes {
		return nil, wireMeta{}, &Error{Kind: ErrorMalformed, Stage: stage, cause: errStdioLimit}
	}
	payload = append(payload, '\n')
	if err := s.write(ctx, payload, stage); err != nil {
		_ = s.closeProcess()
		return nil, wireMeta{}, err
	}
	body, err := s.read(ctx, request.ID, stage)
	if err != nil {
		_ = s.closeProcess()
	}
	return body, wireMeta{}, err
}

func (s *stdioCarrier) Notify(ctx context.Context, method string, params json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stage := stageForMethod(method)
	if err := s.ready(stage); err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil || int64(len(payload)+1) > s.config.MaxBytes {
		return &Error{Kind: ErrorMalformed, Stage: stage, cause: errStdioLimit}
	}
	if err := s.write(ctx, append(payload, '\n'), stage); err != nil {
		_ = s.closeProcess()
		return err
	}
	return nil
}

// RestartLegacy performs the one fresh-process retry allowed after modern
// discovery proves unsupported. The original process tree is fully closed
// before the replacement is started.
func (s *stdioCarrier) RestartLegacy() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restarted {
		return &Error{Kind: ErrorHandshake, Stage: StageInitialize, cause: errStdioRestart}
	}
	s.restarted = true
	if err := s.closeProcess(); err != nil {
		return &Error{Kind: ErrorCleanup, Stage: StageCleanup, cause: err}
	}
	process, err := s.config.Starter(s.config.Spec)
	if err != nil {
		s.closed = true
		var cleanupErr *processCleanupError
		if errors.As(err, &cleanupErr) {
			return &Error{Kind: ErrorCleanup, Stage: StageCleanup, cause: cleanupErr}
		}
		return &Error{Kind: ErrorStart, Stage: StageStart, cause: err}
	}
	s.attach(process)
	return nil
}

func (s *stdioCarrier) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if err := s.closeProcess(); err != nil {
		return &Error{Kind: ErrorCleanup, Stage: StageCleanup, cause: err}
	}
	return nil
}

func (s *stdioCarrier) attach(process ownedProcess) {
	s.process = process
	s.reader = bufio.NewReaderSize(process.Stdout(), 4096)
	s.processDone = false
	s.processErr = nil
	s.closed = false
	go func() {
		_, _ = io.CopyBuffer(io.Discard, process.Stderr(), make([]byte, 32*1024))
	}()
}

func (s *stdioCarrier) ready(stage Stage) error {
	if s.closed || s.process == nil || s.processDone {
		return &Error{Kind: ErrorTransport, Stage: stage, cause: io.ErrClosedPipe}
	}
	return nil
}

func (s *stdioCarrier) closeProcess() error {
	if s.process == nil || s.processDone {
		return s.processErr
	}
	s.processDone = true
	s.processErr = s.process.Close()
	return s.processErr
}

func (s *stdioCarrier) write(ctx context.Context, payload []byte, stage Stage) error {
	result := make(chan error, 1)
	// Bind before starting: a timed-out goroutine may outlive a legacy restart.
	stdin := s.process.Stdin()
	go func() {
		_, err := stdin.Write(payload)
		result <- err
	}()
	select {
	case <-ctx.Done():
		_ = s.closeProcess()
		return &Error{Kind: ErrorTimeout, Stage: stage, cause: ctx.Err()}
	case err := <-result:
		if err != nil {
			return &Error{Kind: ErrorTransport, Stage: stage, cause: err}
		}
		return nil
	}
}

func (s *stdioCarrier) read(ctx context.Context, expectedID int64, stage Stage) ([]byte, error) {
	type result struct {
		body []byte
		err  error
	}
	resultChannel := make(chan result, 1)
	reader := s.reader
	// Ping exists only in the legacy protocol: a modern server must not send it,
	// and a modern client must not answer. During discovery the era is unknown.
	var pong io.Writer
	if s.restarted || stage == StageDiscover {
		pong = s.process.Stdin()
	}
	go func() {
		body, err := readStdioResponse(reader, pong, expectedID, s.config.MaxBytes)
		resultChannel <- result{body: body, err: err}
	}()
	select {
	case <-ctx.Done():
		_ = s.closeProcess()
		return nil, &Error{Kind: ErrorTimeout, Stage: stage, cause: ctx.Err()}
	case response := <-resultChannel:
		if response.err == nil {
			return response.body, nil
		}
		kind := ErrorMalformed
		if errors.Is(response.err, io.EOF) || errors.Is(response.err, io.ErrClosedPipe) {
			kind = ErrorTransport
		}
		return nil, &Error{Kind: kind, Stage: stage, cause: response.err}
	}
}

// readStdioResponse returns the response to expectedID, answering server pings
// on pong meanwhile. A nil pong rejects them like any other server request.
func readStdioResponse(reader *bufio.Reader, pong io.Writer, expectedID, maxBytes int64) ([]byte, error) {
	var consumed int64
	for {
		line, err := readBoundedLine(reader, maxBytes)
		if err != nil {
			return nil, err
		}
		consumed += int64(len(line))
		if consumed > maxBytes {
			return nil, errStdioLimit
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var envelope struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
		}
		if err := json.Unmarshal(trimmed, &envelope); err != nil || envelope.JSONRPC != "2.0" {
			return nil, errStdioID
		}
		if len(envelope.ID) == 0 && envelope.Method != "" {
			continue
		}
		if envelope.Method == "ping" && pong != nil {
			if _, err := pong.Write([]byte(`{"jsonrpc":"2.0","id":` + string(envelope.ID) + `,"result":{}}` + "\n")); err != nil {
				return nil, io.ErrClosedPipe
			}
			continue
		}
		if len(envelope.ID) == 0 || envelope.Method != "" {
			return nil, errStdioID
		}
		var id int64
		if err := json.Unmarshal(envelope.ID, &id); err != nil || id != expectedID {
			return nil, errStdioID
		}
		return append([]byte(nil), trimmed...), nil
	}
}

func readBoundedLine(reader *bufio.Reader, maxBytes int64) ([]byte, error) {
	line := make([]byte, 0, minInt64(maxBytes, 4096))
	for {
		fragment, err := reader.ReadSlice('\n')
		if int64(len(line))+int64(len(fragment)) > maxBytes {
			return nil, errStdioLimit
		}
		line = append(line, fragment...)
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return line, nil
		default:
			return nil, err
		}
	}
}

func minInt64(left, right int64) int {
	if left < right {
		return int(left)
	}
	return int(right)
}

func stageForMethod(method string) Stage {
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
