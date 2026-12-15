//go:build windows

package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func TestProcessTree_Windows(t *testing.T) {
	for _, tc := range []struct {
		name     string
		behavior string
		run      func(*testing.T, *stdioCarrier)
	}{
		{
			name:     "normal close",
			behavior: "hang",
			run: func(t *testing.T, transport *stdioCarrier) {
				t.Helper()
				if err := transport.Close(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:     "timeout",
			behavior: "hang",
			run: func(t *testing.T, transport *stdioCarrier) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				_, _, err := transport.Call(ctx, windowsTreeRequest())
				if err == nil {
					t.Fatal("Call succeeded; want timeout")
				}
			},
		},
		{
			name:     "cancellation",
			behavior: "hang",
			run: func(t *testing.T, transport *stdioCarrier) {
				t.Helper()
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				_, _, err := transport.Call(ctx, windowsTreeRequest())
				if err == nil {
					t.Fatal("Call succeeded; want cancellation")
				}
			},
		},
		{
			name:     "protocol failure",
			behavior: "malformed",
			run: func(t *testing.T, transport *stdioCarrier) {
				t.Helper()
				_, _, err := transport.Call(context.Background(), windowsTreeRequest())
				if err == nil {
					t.Fatal("Call succeeded; want malformed response error")
				}
			},
		},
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
			t.Cleanup(func() { _ = transport.Close() })

			pids := waitHelperPIDs(t, pidFile, 2)
			handles := openWindowsProcessHandles(t, pids)
			for _, handle := range handles {
				t.Cleanup(func() { _ = windows.CloseHandle(handle) })
			}

			tc.run(t, transport)
			if err := transport.Close(); err != nil {
				t.Fatal(err)
			}
			for i, handle := range handles {
				waitWindowsProcessHandle(t, pids[i], handle)
			}
		})
	}
}

func TestResolveWindowsCommandBeforeChangingDirectory(t *testing.T) {
	resolved, err := resolveWindowsCommand(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("resolved command is not absolute: %q", resolved)
	}
}

func TestWindowsEnvironmentBlock(t *testing.T) {
	block, err := windowsEnvironment([]string{"B=two", "A=one"})
	if err != nil {
		t.Fatal(err)
	}
	want := utf16.Encode([]rune("A=one\x00B=two\x00\x00"))
	if !slices.Equal(block, want) {
		t.Fatalf("environment block = %v, want %v", block, want)
	}
	if _, err := windowsEnvironment([]string{"BAD=has\x00nul"}); err == nil {
		t.Fatal("environment with NUL was accepted")
	}
}

func windowsTreeRequest() wireRequest {
	return wireRequest{ID: 1, Method: MethodDiscover, Params: json.RawMessage(`{}`)}
}

func openWindowsProcessHandles(t *testing.T, pids []int) []windows.Handle {
	t.Helper()
	handles := make([]windows.Handle, 0, len(pids))
	for _, pid := range pids {
		windowsPID, err := checkedWindowsPID(pid)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, windowsPID)
		if err != nil {
			for _, opened := range handles {
				_ = windows.CloseHandle(opened)
			}
			t.Fatalf("open process %d: %v", pid, err)
		}
		handles = append(handles, handle)
	}
	return handles
}

func waitWindowsProcessHandle(t *testing.T, pid int, handle windows.Handle) {
	t.Helper()
	result, err := windows.WaitForSingleObject(handle, 3_000)
	if err != nil {
		t.Fatalf("wait for process %d: %v", pid, err)
	}
	if result != windows.WAIT_OBJECT_0 {
		t.Fatalf("process %d survived Job Object close", pid)
	}
}

func TestWindowsProcessOrdersSuspendedAssignmentBeforeResume(t *testing.T) {
	ops := newFakeWindowsProcessOps()
	proc, err := startWindowsProcess(processSpec{Command: `C:\server.exe`}, ops)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ops.eventList(), "create-suspended,create-job,configure-job,assign-job,resume-thread,close-thread"; got != want {
		t.Fatalf("setup events = %q, want %q", got, want)
	}

	if err := proc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := proc.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := ops.waitCount, 1; got != want {
		t.Fatalf("wait count = %d, want %d", got, want)
	}
	if got := ops.closeCount[windows.Handle(10)]; got != 1 {
		t.Fatalf("job close count = %d, want 1", got)
	}
	if got := ops.closeCount[windows.Handle(20)]; got != 1 {
		t.Fatalf("process close count = %d, want 1", got)
	}
}

func TestWindowsProcessSetupFailuresCleanUp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		failEvent     string
		wantTerminate int
		wantJobClose  int
	}{
		{name: "create job", failEvent: "create-job", wantTerminate: 1},
		{name: "configure job", failEvent: "configure-job", wantTerminate: 1, wantJobClose: 1},
		{name: "assign job", failEvent: "assign-job", wantTerminate: 1, wantJobClose: 1},
		{name: "resume thread", failEvent: "resume-thread", wantJobClose: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ops := newFakeWindowsProcessOps()
			ops.failEvent = tc.failEvent
			proc, err := startWindowsProcess(processSpec{Command: `C:\server.exe`}, ops)
			if err == nil || proc != nil {
				t.Fatalf("startWindowsProcess = %#v, %v; want nil, error", proc, err)
			}
			if ops.terminateCount != tc.wantTerminate {
				t.Fatalf("terminate count = %d, want %d", ops.terminateCount, tc.wantTerminate)
			}
			if got := ops.closeCount[windows.Handle(10)]; got != tc.wantJobClose {
				t.Fatalf("job close count = %d, want %d", got, tc.wantJobClose)
			}
			if ops.waitCount != 1 {
				t.Fatalf("wait count = %d, want 1", ops.waitCount)
			}
			if got := ops.closeCount[windows.Handle(20)]; got != 1 {
				t.Fatalf("process close count = %d, want 1", got)
			}
			if got := ops.closeCount[windows.Handle(30)]; got != 1 {
				t.Fatalf("thread close count = %d, want 1", got)
			}
			for name, pipe := range ops.pipes {
				if !pipe.closed {
					t.Errorf("%s pipe was not closed", name)
				}
			}
		})
	}
}

func TestWindowsProcessSetupCleanupWaitIsBounded(t *testing.T) {
	ops := newFakeWindowsProcessOps()
	ops.failEvent = "create-job"
	ops.waitTimeoutErr = true
	proc, err := startWindowsProcess(processSpec{Command: `C:\server.exe`}, ops)
	var cleanupErr *processCleanupError
	if proc != nil || !errors.As(err, &cleanupErr) {
		t.Fatalf("startWindowsProcess = %#v, %v; want cleanup error", proc, err)
	}
	if ops.waitCount != 1 {
		t.Fatalf("bounded wait count = %d, want 1", ops.waitCount)
	}
}

func TestWindowsProcessRejectsScriptsWithoutCreatingProcess(t *testing.T) {
	for _, command := range []string{`C:\server.cmd`, `C:\SERVER.BAT`} {
		ops := newFakeWindowsProcessOps()
		proc, err := startWindowsProcess(processSpec{Command: command}, ops)
		if err == nil || proc != nil {
			t.Fatalf("startWindowsProcess(%q) = %#v, %v; want nil, error", command, proc, err)
		}
		if got := ops.eventList(); got != "" {
			t.Fatalf("events after rejecting %q = %q", command, got)
		}
	}
}

type fakeWindowsProcessOps struct {
	mu             sync.Mutex
	events         []string
	failEvent      string
	waitCount      int
	terminateCount int
	closeCount     map[windows.Handle]int
	jobClosed      chan struct{}
	jobClose       sync.Once
	pipes          map[string]*trackingWindowsPipe
	waitTimeoutErr bool
}

func newFakeWindowsProcessOps() *fakeWindowsProcessOps {
	return &fakeWindowsProcessOps{
		closeCount: make(map[windows.Handle]int),
		jobClosed:  make(chan struct{}),
		pipes: map[string]*trackingWindowsPipe{
			"stdin":  {},
			"stdout": {},
			"stderr": {},
		},
	}
}

func (o *fakeWindowsProcessOps) createSuspended(processSpec) (*windowsLaunch, error) {
	if err := o.record("create-suspended"); err != nil {
		return nil, err
	}
	return &windowsLaunch{
		stdin:   o.pipes["stdin"],
		stdout:  o.pipes["stdout"],
		stderr:  o.pipes["stderr"],
		process: windows.Handle(20),
		thread:  windows.Handle(30),
	}, nil
}

func (o *fakeWindowsProcessOps) createJob() (windows.Handle, error) {
	if err := o.record("create-job"); err != nil {
		return 0, err
	}
	return windows.Handle(10), nil
}

func (o *fakeWindowsProcessOps) configureKillOnClose(windows.Handle) error {
	return o.record("configure-job")
}

func (o *fakeWindowsProcessOps) assignProcess(windows.Handle, windows.Handle) error {
	return o.record("assign-job")
}

func (o *fakeWindowsProcessOps) resumeThread(windows.Handle) error {
	return o.record("resume-thread")
}

func (o *fakeWindowsProcessOps) terminateProcess(windows.Handle) error {
	o.mu.Lock()
	o.terminateCount++
	o.mu.Unlock()
	return nil
}

func (o *fakeWindowsProcessOps) waitProcess(windows.Handle) error {
	o.mu.Lock()
	o.waitCount++
	o.mu.Unlock()
	select {
	case <-o.jobClosed:
	default:
		if o.failEvent == "resume-thread" {
			<-o.jobClosed
		}
	}
	return nil
}

func (o *fakeWindowsProcessOps) waitProcessTimeout(windows.Handle, time.Duration) error {
	o.mu.Lock()
	o.waitCount++
	fail := o.waitTimeoutErr
	o.mu.Unlock()
	if fail {
		return errors.New("forced bounded wait failure")
	}
	return nil
}

func (o *fakeWindowsProcessOps) closeHandle(handle windows.Handle) error {
	o.mu.Lock()
	o.closeCount[handle]++
	o.mu.Unlock()
	if handle == windows.Handle(10) {
		o.jobClose.Do(func() { close(o.jobClosed) })
	}
	if handle == windows.Handle(30) {
		return o.record("close-thread")
	}
	return nil
}

func (o *fakeWindowsProcessOps) record(event string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, event)
	if event == o.failEvent {
		return errors.New("forced " + event + " failure")
	}
	return nil
}

func (o *fakeWindowsProcessOps) eventList() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.events, ",")
}

type trackingWindowsPipe struct {
	closed bool
}

func (p *trackingWindowsPipe) Read([]byte) (int, error)    { return 0, io.EOF }
func (p *trackingWindowsPipe) Write(b []byte) (int, error) { return len(b), nil }
func (p *trackingWindowsPipe) Close() error {
	p.closed = true
	return nil
}

func waitHelperPIDs(t *testing.T, path string, count int) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path) //nolint:gosec // path is a test-owned TempDir sentinel.
		if err == nil {
			fields := strings.Fields(string(data))
			if len(fields) >= count {
				pids := make([]int, 0, count)
				for _, field := range fields[:count] {
					pid, convErr := strconv.Atoi(field)
					if convErr != nil {
						t.Fatal(convErr)
					}
					pids = append(pids, pid)
				}
				return pids
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("helper did not publish %d pids", count)
	return nil
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	windowsPID, err := checkedWindowsPID(pid)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, windowsPID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return
	}
	if err != nil {
		t.Fatalf("open process %d: %v", pid, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	result, err := windows.WaitForSingleObject(handle, 3_000)
	if err != nil {
		t.Fatalf("wait for process %d: %v", pid, err)
	}
	if result != windows.WAIT_OBJECT_0 {
		t.Fatalf("process %d is still alive", pid)
	}
}

func checkedWindowsPID(pid int) (uint32, error) {
	if pid <= 0 || uint64(pid) > uint64(^uint32(0)) {
		return 0, fmt.Errorf("invalid Windows process id %d", pid)
	}
	return uint32(pid), nil
}
