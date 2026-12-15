package probe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStdio_Framing(t *testing.T) {
	proc := newFakeOwnedProcess("server ready\n" + rpcResult(7, `{"ok":true}`) + "\n")
	transport, err := newStdioCarrier(stdioConfig{
		Spec:     processSpec{Command: "fake"},
		MaxBytes: 1024,
		Starter:  fakeStarter(proc),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = transport.Close() }()

	body, _, err := transport.Call(context.Background(), wireRequest{ID: 7, Method: MethodDiscover, Params: jsonObject(`{"x":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != rpcResult(7, `{"ok":true}`) {
		t.Fatalf("response = %s", body)
	}
	if got := proc.stdin.String(); got != `{"jsonrpc":"2.0","id":7,"method":"server/discover","params":{"x":1}}`+"\n" {
		t.Fatalf("request = %q", got)
	}
	if err := transport.Notify(context.Background(), MethodInitialized, jsonObject(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(proc.stdin.String(), `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`+"\n") {
		t.Fatalf("notification missing: %q", proc.stdin.String())
	}
}

func TestStdio_SkipsServerNotificationsWithinBound(t *testing.T) {
	notification := `{"jsonrpc":"2.0","method":"notifications/tools/list_changed","params":{}}`
	proc := newFakeOwnedProcess(notification + "\n" + rpcResult(7, `{"ok":true}`) + "\n")
	transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 1024, Starter: fakeStarter(proc)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = transport.Close() }()
	body, _, callErr := transport.Call(context.Background(), wireRequest{ID: 7, Method: MethodDiscover, Params: jsonObject(`{}`)})
	if callErr != nil || string(body) != rpcResult(7, `{"ok":true}`) {
		t.Fatalf("body/error = %q / %v", body, callErr)
	}
}

func TestStdio_AnswersLegacyPing(t *testing.T) {
	const (
		stringPing = `{"jsonrpc":"2.0","id":"ping-1","method":"ping"}` + "\n"
		sameIDPing = `{"jsonrpc":"2.0","id":7,"method":"ping"}` + "\n"
	)
	call := func(t *testing.T, method string, restart bool) (string, error) {
		t.Helper()
		var proc *fakeOwnedProcess
		transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 1024, Starter: func(processSpec) (ownedProcess, error) {
			proc = newFakeOwnedProcess(stringPing + sameIDPing + rpcResult(7, `{"ok":true}`) + "\n")
			return proc, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = transport.Close() }()
		if restart {
			if err := transport.RestartLegacy(); err != nil {
				t.Fatal(err)
			}
		}
		body, _, callErr := transport.Call(context.Background(), wireRequest{ID: 7, Method: method, Params: jsonObject(`{}`)})
		if callErr == nil && string(body) != rpcResult(7, `{"ok":true}`) {
			t.Fatalf("body = %s", body)
		}
		return proc.stdin.String(), callErr
	}

	pongs := `{"jsonrpc":"2.0","id":"ping-1","result":{}}` + "\n" + rpcResult(7, `{}`) + "\n"
	for _, tc := range []struct {
		method  string
		restart bool
	}{{MethodDiscover, false}, {MethodInitialize, true}, {MethodToolsList, true}} {
		if written, err := call(t, tc.method, tc.restart); err != nil || !strings.HasSuffix(written, "\n"+pongs) {
			t.Errorf("%s: written/error = %q / %v", tc.method, written, err)
		}
	}

	written, err := call(t, MethodToolsList, false)
	var probeErr *Error
	if !errors.As(err, &probeErr) || probeErr.Kind != ErrorMalformed || strings.Contains(written, `"result"`) {
		t.Errorf("modern ping: written/error = %q / %v", written, err)
	}
}

func TestStdio_Errors(t *testing.T) {
	tests := []struct {
		name string
		out  string
		kind ErrorKind
	}{
		{name: "eof", kind: ErrorTransport},
		{name: "malformed", out: "{not-json}\n", kind: ErrorMalformed},
		{name: "wrong id", out: rpcResult(9, `{}`) + "\n", kind: ErrorMalformed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proc := newFakeOwnedProcess(tc.out)
			transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 1024, Starter: fakeStarter(proc)})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = transport.Close() }()
			_, _, callErr := transport.Call(context.Background(), wireRequest{ID: 1, Method: MethodDiscover, Params: jsonObject(`{}`)})
			var probeErr *Error
			if !errors.As(callErr, &probeErr) || probeErr.Kind != tc.kind || probeErr.Stage != StageDiscover {
				t.Fatalf("Call error = %#v", callErr)
			}
			if proc.closeCount != 1 {
				t.Fatalf("process close count = %d", proc.closeCount)
			}
		})
	}
}

func TestStdio_Bounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  string
	}{
		{name: "response", out: `{"jsonrpc":"2.0","id":1,"result":{"value":"` + strings.Repeat("x", 200) + `"}}` + "\n"},
		{name: "noise", out: strings.Repeat("noise\n", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 64, Starter: fakeStarter(newFakeOwnedProcess(tc.out))})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = transport.Close() }()
			_, _, callErr := transport.Call(context.Background(), wireRequest{ID: 1, Method: MethodDiscover, Params: jsonObject(`{}`)})
			var probeErr *Error
			if !errors.As(callErr, &probeErr) || probeErr.Kind != ErrorMalformed {
				t.Fatalf("Call error = %#v", callErr)
			}
		})
	}
}

func TestStdio_Timeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		context func() (context.Context, context.CancelFunc)
	}{
		{name: "deadline", context: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}},
		{name: "cancellation", context: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, func() {}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			proc := &fakeOwnedProcess{stdin: &closeBuffer{}, stdout: reader, stderr: io.NopCloser(strings.NewReader(""))}
			proc.onClose = func() { _ = writer.Close() }
			transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 1024, Starter: fakeStarter(proc)})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := tc.context()
			defer cancel()
			_, _, callErr := transport.Call(ctx, wireRequest{ID: 1, Method: MethodDiscover, Params: jsonObject(`{}`)})
			var probeErr *Error
			if !errors.As(callErr, &probeErr) || probeErr.Kind != ErrorTimeout || proc.closeCount != 1 {
				t.Fatalf("Call error/close = %#v, %d", callErr, proc.closeCount)
			}
		})
	}
}

func TestStdio_LegacyRestart(t *testing.T) {
	first := newFakeOwnedProcess("")
	second := newFakeOwnedProcess(rpcResult(2, `{}`) + "\n")
	starts := 0
	starter := func(processSpec) (ownedProcess, error) {
		starts++
		switch starts {
		case 1:
			return first, nil
		case 2:
			return second, nil
		default:
			return nil, errors.New("unexpected third start")
		}
	}
	transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, MaxBytes: 1024, Starter: starter})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = transport.Close() }()
	if err := transport.RestartLegacy(); err != nil {
		t.Fatal(err)
	}
	if first.closeCount != 1 || starts != 2 {
		t.Fatalf("first close/starts = %d, %d", first.closeCount, starts)
	}
	if err := transport.RestartLegacy(); err == nil || starts != 2 {
		t.Fatalf("second restart = %v, starts=%d", err, starts)
	}
}

func TestStdio_LegacyRestartStopsOnPriorCleanupFailure(t *testing.T) {
	first := newFakeOwnedProcess("")
	first.closeErr = errors.New("cleanup failed")
	starts := 0
	transport, err := newStdioCarrier(stdioConfig{
		Spec: processSpec{Command: "fake"}, MaxBytes: 1024,
		Starter: func(processSpec) (ownedProcess, error) {
			starts++
			return first, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = transport.Call(context.Background(), wireRequest{ID: 1, Method: MethodDiscover, Params: jsonObject(`{}`)})
	if err := transport.RestartLegacy(); err == nil || starts != 1 || first.closeCount != 1 {
		t.Fatalf("restart=%v starts=%d closes=%d", err, starts, first.closeCount)
	}
}

func TestStdio_Redaction(t *testing.T) {
	canary := "CANARY-STDIO-REDACT"
	transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: canary}, MaxBytes: 16, Starter: func(processSpec) (ownedProcess, error) {
		return nil, errors.New(canary)
	}})
	if transport != nil || err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("constructor leaked secret: %#v, %v", transport, err)
	}
}

func TestStdio_StartupCleanupFailureIsClassified(t *testing.T) {
	transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, Starter: func(processSpec) (ownedProcess, error) {
		return nil, &processCleanupError{err: errors.New("rollback timeout")}
	}})
	var probeErr *Error
	if transport != nil || !errors.As(err, &probeErr) || probeErr.Kind != ErrorCleanup || probeErr.Stage != StageCleanup {
		t.Fatalf("transport/error = %#v / %#v", transport, err)
	}
}

func TestStdio_RestartCleanupFailureIsClassified(t *testing.T) {
	first := newFakeOwnedProcess("")
	starts := 0
	transport, err := newStdioCarrier(stdioConfig{Spec: processSpec{Command: "fake"}, Starter: func(processSpec) (ownedProcess, error) {
		starts++
		if starts == 1 {
			return first, nil
		}
		return nil, &processCleanupError{err: errors.New("rollback timeout")}
	}})
	if err != nil {
		t.Fatal(err)
	}
	err = transport.RestartLegacy()
	var probeErr *Error
	if !errors.As(err, &probeErr) || probeErr.Kind != ErrorCleanup || probeErr.Stage != StageCleanup {
		t.Fatalf("restart error = %#v", err)
	}
}

func TestProcessTreeStdioExitPaths(t *testing.T) {
	for _, tc := range []struct {
		name     string
		behavior string
		context  func() (context.Context, context.CancelFunc)
		wantErr  bool
	}{
		{name: "success", behavior: "success", context: backgroundContext},
		{name: "malformed", behavior: "malformed", context: backgroundContext, wantErr: true},
		{name: "timeout", behavior: "hang", context: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}, wantErr: true},
		{name: "cancellation", behavior: "hang", context: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, func() {}
		}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pids")
			transport, err := newStdioCarrier(stdioConfig{
				Spec: processSpec{
					Command: os.Args[0],
					Args:    []string{"-test.run=^TestProbeHelperProcess$"},
					Env: append(os.Environ(),
						helperModeEnv+"=tree-stdio",
						helperPIDFile+"="+pidFile,
						"MCP_DOCTOR_TEST_STDIO_BEHAVIOR="+tc.behavior,
					),
				},
				MaxBytes: 1024,
			})
			if err != nil {
				t.Fatal(err)
			}
			pids := waitHelperPIDs(t, pidFile, 2)
			ctx, cancel := tc.context()
			defer cancel()
			_, _, callErr := transport.Call(ctx, wireRequest{ID: 1, Method: MethodDiscover, Params: jsonObject(`{}`)})
			if (callErr != nil) != tc.wantErr {
				t.Fatalf("Call error = %v, want error %t", callErr, tc.wantErr)
			}
			if err := transport.Close(); err != nil {
				t.Fatal(err)
			}
			for _, pid := range pids {
				waitProcessGone(t, pid)
			}
		})
	}
}

func backgroundContext() (context.Context, context.CancelFunc) {
	return context.Background(), func() {}
}

func rpcResult(id int64, result string) string {
	return `{"jsonrpc":"2.0","id":` + stringInt(id) + `,"result":` + result + `}`
}

func jsonObject(value string) []byte { return []byte(value) }

type fakeOwnedProcess struct {
	stdin      *closeBuffer
	stdout     io.ReadCloser
	stderr     io.ReadCloser
	onClose    func()
	closeErr   error
	closeCount int
}

func newFakeOwnedProcess(stdout string) *fakeOwnedProcess {
	return &fakeOwnedProcess{
		stdin:  &closeBuffer{},
		stdout: io.NopCloser(strings.NewReader(stdout)),
		stderr: io.NopCloser(strings.NewReader("")),
	}
}

func (p *fakeOwnedProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *fakeOwnedProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *fakeOwnedProcess) Stderr() io.ReadCloser { return p.stderr }
func (p *fakeOwnedProcess) Close() error {
	p.closeCount++
	_ = p.stdin.Close()
	_ = p.stdout.Close()
	_ = p.stderr.Close()
	if p.onClose != nil {
		p.onClose()
	}
	return p.closeErr
}

type closeBuffer struct {
	bytes.Buffer
	closed bool
}

func (b *closeBuffer) Close() error { b.closed = true; return nil }

func fakeStarter(proc ownedProcess) processStarter {
	return func(processSpec) (ownedProcess, error) { return proc, nil }
}

func stringInt(value int64) string {
	const digits = "0123456789"
	if value >= 0 && value < 10 {
		return string(digits[value])
	}
	panic("test helper only accepts one digit")
}
