//go:build windows

package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowsProcessWait = 2 * time.Second

type windowsLaunch struct {
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.ReadCloser
	process windows.Handle
	thread  windows.Handle
}

type windowsProcessOps interface {
	createSuspended(processSpec) (*windowsLaunch, error)
	createJob() (windows.Handle, error)
	configureKillOnClose(windows.Handle) error
	assignProcess(windows.Handle, windows.Handle) error
	resumeThread(windows.Handle) error
	terminateProcess(windows.Handle) error
	waitProcess(windows.Handle) error
	waitProcessTimeout(windows.Handle, time.Duration) error
	closeHandle(windows.Handle) error
}

type windowsProcess struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	job    windows.Handle
	ops    windowsProcessOps

	waitDone chan struct{}
	waitErr  error
	close    sync.Once
	closeErr error
}

func startProcess(spec processSpec) (ownedProcess, error) {
	return startWindowsProcess(spec, realWindowsProcessOps{})
}

func startWindowsProcess(spec processSpec, ops windowsProcessOps) (ownedProcess, error) {
	ext := strings.ToLower(filepath.Ext(spec.Command))
	if ext == ".cmd" || ext == ".bat" {
		return nil, fmt.Errorf("windows script executables are not supported: %s", ext)
	}

	launch, err := ops.createSuspended(spec)
	if err != nil {
		return nil, fmt.Errorf("create suspended process: %w", err)
	}

	job, err := ops.createJob()
	if err != nil {
		return nil, cleanupWindowsLaunch(ops, launch, 0, false, fmt.Errorf("create Job Object: %w", err))
	}
	if err := ops.configureKillOnClose(job); err != nil {
		return nil, cleanupWindowsLaunch(ops, launch, job, false, fmt.Errorf("configure Job Object: %w", err))
	}
	if err := ops.assignProcess(job, launch.process); err != nil {
		return nil, cleanupWindowsLaunch(ops, launch, job, false, fmt.Errorf("assign process to Job Object: %w", err))
	}
	if err := ops.resumeThread(launch.thread); err != nil {
		return nil, cleanupWindowsLaunch(ops, launch, job, true, fmt.Errorf("resume initial process thread: %w", err))
	}
	err = ops.closeHandle(launch.thread)
	launch.thread = 0
	if err != nil {
		return nil, cleanupWindowsLaunch(ops, launch, job, true, fmt.Errorf("close initial thread handle: %w", err))
	}

	proc := &windowsProcess{
		stdin:    launch.stdin,
		stdout:   launch.stdout,
		stderr:   launch.stderr,
		job:      job,
		ops:      ops,
		waitDone: make(chan struct{}),
	}
	go func() {
		proc.waitErr = ops.waitProcess(launch.process)
		proc.waitErr = errors.Join(proc.waitErr, ops.closeHandle(launch.process))
		close(proc.waitDone)
	}()
	return proc, nil
}

func cleanupWindowsLaunch(ops windowsProcessOps, launch *windowsLaunch, job windows.Handle, assigned bool, primary error) error {
	cleanupErr := error(nil)
	if assigned {
		cleanupErr = errors.Join(cleanupErr, ops.closeHandle(job))
		job = 0
	} else {
		cleanupErr = errors.Join(cleanupErr, ops.terminateProcess(launch.process))
	}
	if launch.thread != 0 {
		cleanupErr = errors.Join(cleanupErr, ops.closeHandle(launch.thread))
	}
	cleanupErr = errors.Join(cleanupErr, ops.waitProcessTimeout(launch.process, windowsProcessWait))
	cleanupErr = errors.Join(cleanupErr, ops.closeHandle(launch.process))
	if job != 0 {
		cleanupErr = errors.Join(cleanupErr, ops.closeHandle(job))
	}
	cleanupErr = errors.Join(cleanupErr, launch.stdin.Close(), launch.stdout.Close(), launch.stderr.Close())
	if cleanupErr != nil {
		return &processCleanupError{err: errors.Join(primary, cleanupErr)}
	}
	return primary
}

func (p *windowsProcess) Stdin() io.WriteCloser { return p.stdin }

func (p *windowsProcess) Stdout() io.ReadCloser { return p.stdout }

func (p *windowsProcess) Stderr() io.ReadCloser { return p.stderr }

func (p *windowsProcess) Close() error {
	p.close.Do(func() {
		p.closeErr = p.closeTree()
	})
	return p.closeErr
}

func (p *windowsProcess) closeTree() error {
	cleanupErr := p.stdin.Close()
	cleanupErr = errors.Join(cleanupErr, p.ops.closeHandle(p.job))
	select {
	case <-p.waitDone:
		cleanupErr = errors.Join(cleanupErr, p.waitErr)
	case <-time.After(windowsProcessWait):
		cleanupErr = errors.Join(cleanupErr, errors.New("process did not exit after Job Object close"))
	}
	cleanupErr = errors.Join(cleanupErr, p.stdout.Close(), p.stderr.Close())
	return cleanupErr
}

type realWindowsProcessOps struct{}

func (realWindowsProcessOps) createSuspended(spec processSpec) (*windowsLaunch, error) {
	command, err := resolveWindowsCommand(spec.Command)
	if err != nil {
		return nil, fmt.Errorf("resolve executable: %w", err)
	}
	spec.Command = command

	stdin, childStdin, err := createWindowsPipe(false, "mcp-doctor-stdin")
	if err != nil {
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, childStdout, err := createWindowsPipe(true, "mcp-doctor-stdout")
	if err != nil {
		_ = stdin.Close()
		_ = windows.CloseHandle(childStdin)
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, childStderr, err := createWindowsPipe(true, "mcp-doctor-stderr")
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = windows.CloseHandle(childStdin)
		_ = windows.CloseHandle(childStdout)
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	closeParentPipes := func() {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
	}
	closeChildPipes := func() {
		_ = windows.CloseHandle(childStdin)
		_ = windows.CloseHandle(childStdout)
		_ = windows.CloseHandle(childStderr)
	}

	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{spec.Command}, spec.Args...)))
	if err != nil {
		closeChildPipes()
		closeParentPipes()
		return nil, fmt.Errorf("encode command line: %w", err)
	}
	environment, err := windowsEnvironment(spec.Env)
	if err != nil {
		closeChildPipes()
		closeParentPipes()
		return nil, err
	}
	var currentDirectory *uint16
	if spec.Dir != "" {
		currentDirectory, err = windows.UTF16PtrFromString(spec.Dir)
		if err != nil {
			closeChildPipes()
			closeParentPipes()
			return nil, fmt.Errorf("encode working directory: %w", err)
		}
	}

	startup := windows.StartupInfo{
		Cb:        uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Flags:     windows.STARTF_USESTDHANDLES,
		StdInput:  childStdin,
		StdOutput: childStdout,
		StdErr:    childStderr,
	}
	var processInfo windows.ProcessInformation
	err = windows.CreateProcess(
		nil,
		commandLine,
		nil,
		nil,
		true,
		windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT,
		&environment[0],
		currentDirectory,
		&startup,
		&processInfo,
	)
	closeChildPipes()
	if err != nil {
		closeParentPipes()
		return nil, err
	}
	return &windowsLaunch{
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
		process: processInfo.Process,
		thread:  processInfo.Thread,
	}, nil
}

// resolveWindowsCommand matches os/exec command lookup before CreateProcess is
// given a different working directory. Without this, relative test binaries
// and PATH-resolved commands are looked up from the child's directory.
func resolveWindowsCommand(command string) (string, error) {
	path, err := exec.LookPath(command)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func createWindowsPipe(parentReads bool, name string) (*os.File, windows.Handle, error) {
	security := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	var readHandle, writeHandle windows.Handle
	if err := windows.CreatePipe(&readHandle, &writeHandle, &security, 0); err != nil {
		return nil, 0, err
	}
	parentHandle, childHandle := writeHandle, readHandle
	if parentReads {
		parentHandle, childHandle = readHandle, writeHandle
	}
	if err := windows.SetHandleInformation(parentHandle, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		_ = windows.CloseHandle(readHandle)
		_ = windows.CloseHandle(writeHandle)
		return nil, 0, err
	}
	return os.NewFile(uintptr(parentHandle), name), childHandle, nil
}

func windowsEnvironment(env []string) ([]uint16, error) {
	if env == nil {
		env = os.Environ()
	}
	env = slices.Clone(env)
	for _, entry := range env {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, errors.New("environment contains NUL")
		}
	}
	slices.SortFunc(env, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	// CreateProcess expects NUL-separated UTF-16 entries followed by an extra
	// NUL. UTF16FromString cannot be used because it rejects embedded NULs.
	return utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00")), nil
}

func (realWindowsProcessOps) createJob() (windows.Handle, error) {
	return windows.CreateJobObject(nil, nil)
}

func (realWindowsProcessOps) configureKillOnClose(job windows.Handle) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), //nolint:gosec // SetInformationJobObject requires a pointer to this fixed Windows structure.
		uint32(unsafe.Sizeof(info)),
	)
	return err
}

func (realWindowsProcessOps) assignProcess(job, process windows.Handle) error {
	return windows.AssignProcessToJobObject(job, process)
}

func (realWindowsProcessOps) resumeThread(thread windows.Handle) error {
	_, err := windows.ResumeThread(thread)
	return err
}

func (realWindowsProcessOps) terminateProcess(process windows.Handle) error {
	return windows.TerminateProcess(process, 1)
}

func (realWindowsProcessOps) waitProcess(process windows.Handle) error {
	result, err := windows.WaitForSingleObject(process, windows.INFINITE)
	if err != nil {
		return err
	}
	if result != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("wait for process returned %#x", result)
	}
	return nil
}

func (realWindowsProcessOps) waitProcessTimeout(process windows.Handle, timeout time.Duration) error {
	millis := timeout.Milliseconds()
	if millis < 1 {
		millis = 1
	}
	result, err := windows.WaitForSingleObject(process, uint32(millis)) //nolint:gosec // The fixed cleanup timeout is far below uint32 overflow.
	if err != nil {
		return err
	}
	if result == uint32(windows.WAIT_TIMEOUT) {
		return errors.New("process did not exit during startup cleanup")
	}
	if result != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("bounded wait for process returned %#x", result)
	}
	return nil
}

func (realWindowsProcessOps) closeHandle(handle windows.Handle) error {
	return windows.CloseHandle(handle)
}
