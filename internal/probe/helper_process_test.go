package probe

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	helperModeEnv = "MCP_DOCTOR_TEST_HELPER"
	helperPIDFile = "MCP_DOCTOR_TEST_PID_FILE"
)

// TestProbeHelperProcess is invoked in a subprocess by the process transport tests.
func TestProbeHelperProcess(_ *testing.T) {
	switch os.Getenv(helperModeEnv) {
	case "probe-modern", "probe-legacy":
		serveProbeHelper()
		os.Exit(0)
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
		cmd := startHelperChild()
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = cmd.Wait()
		os.Exit(0)
	case "tree-stdio":
		appendHelperPID(os.Getpid())
		cmd := startHelperChild()
		waitForHelperChild()
		switch os.Getenv("MCP_DOCTOR_TEST_STDIO_BEHAVIOR") {
		case "success":
			_, _ = io.WriteString(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n")
		case "malformed":
			_, _ = io.WriteString(os.Stdout, "{not-json}\n")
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

func serveProbeHelper() {
	if os.Getenv("MCP_DOCTOR_TEST_VALUE") != "configured" {
		os.Exit(96)
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(97)
		}
		if request.ID == nil {
			continue
		}
		var result any
		switch request.Method {
		case MethodDiscover:
			if os.Getenv(helperModeEnv) == "probe-legacy" {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": *request.ID, "error": map[string]any{"code": -32601}})
				continue
			}
			result = map[string]any{"supportedVersions": []string{ModernVersion}, "capabilities": map[string]any{"tools": map[string]any{}}, "resultType": "complete", "ttlMs": 1, "cacheScope": "private"}
		case MethodInitialize:
			result = map[string]any{"protocolVersion": LegacyVersion, "capabilities": map[string]any{"resources": map[string]any{}}}
		case MethodToolsList:
			result = map[string]any{"tools": []any{}, "resultType": "complete", "ttlMs": 1, "cacheScope": "private"}
		case MethodResourcesList:
			result = map[string]any{"resources": []any{}}
		default:
			os.Exit(98)
		}
		if encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": *request.ID, "result": result}) != nil {
			os.Exit(99)
		}
	}
}

func startHelperChild() *exec.Cmd {
	//nolint:noctx // The child must inherit the helper's process group so the transport owns its cleanup.
	cmd := exec.Command(os.Args[0], "-test.run=^TestProbeHelperProcess$") // #nosec G204,G702 -- re-executes the fixed current test binary with a fixed selector.
	cmd.Env = append(os.Environ(), helperModeEnv+"=tree-child")
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		os.Exit(92)
	}
	return cmd
}

func waitForHelperChild() {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		// #nosec G703 -- the parent test supplies a private temporary sentinel path.
		data, err := os.ReadFile(os.Getenv(helperPIDFile))
		if err == nil && len(strings.Fields(string(data))) >= 2 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	os.Exit(95)
}

func appendHelperPID(pid int) {
	path := os.Getenv(helperPIDFile)
	// #nosec G703 -- the parent test supplies a private temporary sentinel path.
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
