//go:build unix

package probe

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUnixProcessDirectArgumentsEnvironmentAndCwd(t *testing.T) {
	dir := t.TempDir()
	proc, err := startProcess(processSpec{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProbeHelperProcess$", "literal arg", "$(not-a-shell)"},
		Env: append(os.Environ(),
			helperModeEnv+"=inspect",
			"MCP_DOCTOR_TEST_VALUE=CANARY-exact-env",
		),
		Dir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Close() })

	line, err := bufio.NewReader(proc.Stdout()).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Args []string `json:"args"`
		Env  string   `json:"env"`
		Cwd  string   `json:"cwd"`
	}
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatal(err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Env != "CANARY-exact-env" || got.Cwd != realDir {
		t.Fatalf("helper env/cwd = %q, %q", got.Env, got.Cwd)
	}
	joined := strings.Join(got.Args, "\x00")
	if !strings.Contains(joined, "literal arg") || !strings.Contains(joined, "$(not-a-shell)") {
		t.Fatalf("helper args = %q", got.Args)
	}
	if err := proc.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessTreeUnix(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	proc, err := startProcess(processSpec{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestProbeHelperProcess$"},
		Env: append(os.Environ(),
			helperModeEnv+"=tree-root",
			helperPIDFile+"="+pidFile,
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Close() })

	pids := waitHelperPIDs(t, pidFile, 2)
	if err := proc.Close(); err != nil {
		t.Fatal(err)
	}
	for _, pid := range pids {
		waitProcessGone(t, pid)
	}
}

func TestProcessSetupFailureUnix(t *testing.T) {
	proc, err := startProcess(processSpec{Command: filepath.Join(t.TempDir(), "missing")})
	if err == nil || proc != nil {
		t.Fatalf("startProcess = %#v, %v; want nil, error", proc, err)
	}
}

func waitHelperPIDs(t *testing.T, path string, count int) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		// #nosec G304 -- path is the private temporary sentinel created by this test.
		data, err := os.ReadFile(path)
		if err == nil {
			lines := strings.Fields(string(data))
			if len(lines) >= count {
				pids := make([]int, 0, count)
				for _, line := range lines[:count] {
					pid, convErr := strconv.Atoi(line)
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
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("process %d is still alive", pid)
}
