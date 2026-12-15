//go:build unix

package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	processStdinGrace = 50 * time.Millisecond
	processTermGrace  = 250 * time.Millisecond
	processKillGrace  = 2 * time.Second
)

type unixProcess struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	pgid   int

	waitDone chan struct{}
	close    sync.Once
	closeErr error
}

func startProcess(spec processSpec) (ownedProcess, error) {
	//nolint:noctx // Process-group ownership handles cancellation, tree cleanup, and the single Wait call.
	cmd := exec.Command(spec.Command, spec.Args...) // #nosec G204 -- explicit consent is enforced by the CLI caller.
	cmd.Env = spec.Env
	cmd.Dir = spec.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	childStdin, stdin, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		_ = childStdin.Close()
		_ = stdin.Close()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, childStderr, err := os.Pipe()
	if err != nil {
		_ = childStdin.Close()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = childStdout.Close()
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	cmd.Stdin = childStdin
	cmd.Stdout = childStdout
	cmd.Stderr = childStderr
	if err := cmd.Start(); err != nil {
		_ = childStdin.Close()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = childStdout.Close()
		_ = stderr.Close()
		_ = childStderr.Close()
		return nil, fmt.Errorf("start process: %w", err)
	}
	_ = childStdin.Close()
	_ = childStdout.Close()
	_ = childStderr.Close()

	proc := &unixProcess{
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		pgid:     cmd.Process.Pid,
		waitDone: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(proc.waitDone)
	}()
	return proc, nil
}

func (p *unixProcess) Stdin() io.WriteCloser { return p.stdin }

func (p *unixProcess) Stdout() io.ReadCloser { return p.stdout }

func (p *unixProcess) Stderr() io.ReadCloser { return p.stderr }

func (p *unixProcess) Close() error {
	p.close.Do(func() { p.closeErr = p.closeTree() })
	return p.closeErr
}

func (p *unixProcess) closeTree() error {
	_ = p.stdin.Close()
	waitFor(p.waitDone, processStdinGrace)

	var cleanupErr error
	if err := signalGroup(p.pgid, syscall.SIGTERM); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	waitFor(p.waitDone, processTermGrace)

	// Always signal the saved group even if the root already exited: a
	// descendant may still own the process group.
	if err := signalGroup(p.pgid, syscall.SIGKILL); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if !waitFor(p.waitDone, processKillGrace) {
		cleanupErr = errors.Join(cleanupErr, errors.New("process did not exit after kill"))
	}
	_ = p.stdout.Close()
	_ = p.stderr.Close()
	return cleanupErr
}

func signalGroup(pgid int, signal syscall.Signal) error {
	err := syscall.Kill(-pgid, signal)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("signal process group: %w", err)
}

func waitFor(done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
