package probe

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

const (
	helperModeEnv = "MCP_DOCTOR_TEST_HELPER"
	helperPIDFile = "MCP_DOCTOR_TEST_PID_FILE"
)

// TestProbeHelperProcess is invoked in a subprocess by the process transport tests.
func TestProbeHelperProcess(t *testing.T) {
	switch os.Getenv(helperModeEnv) {
	case "inspect":
		cwd, err := os.Getwd()
		if err != nil {
			os.Exit(91)
		}
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			Args []string `json:"args"`
			Env  string   `json:"env"`
			Cwd  string   `json:"cwd"`
		}{Args: os.Args, Env: os.Getenv("MCP_DOCTOR_TEST_VALUE"), Cwd: cwd})
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "tree-root":
		appendHelperPID(os.Getpid())
		cmd := exec.Command(os.Args[0], "-test.run=^TestProbeHelperProcess$")
		cmd.Env = append(os.Environ(), helperModeEnv+"=tree-child")
		cmd.Stdin = nil
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			os.Exit(92)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = cmd.Wait()
		os.Exit(0)
	case "tree-child":
		appendHelperPID(os.Getpid())
		select {}
	default:
		return
	}
}

func appendHelperPID(pid int) {
	path := os.Getenv(helperPIDFile)
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(93)
	}
	_, err = file.WriteString(strconv.Itoa(pid) + "\n")
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		os.Exit(94)
	}
}
