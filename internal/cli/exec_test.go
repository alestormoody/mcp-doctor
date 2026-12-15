package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
	"github.com/alestormoody/mcp-doctor/internal/probe"
)

func TestExecStaticCommandsCannotReachTestAuthority(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"clients"}, {"servers"}, {"validate"}} {
		calls := 0
		deps := testDependencies{
			load: func() ([]clients.Server, []diag.Finding) {
				t.Fatal("static command reached test loader")
				return nil, nil
			},
			input: &errorReader{err: io.ErrUnexpectedEOF}, interactive: func(io.Reader) bool { return false },
			ci:    func() bool { return false },
			probe: func(context.Context, clients.Server, probe.Options) probe.Result { calls++; return probe.Result{} },
		}
		var out, errOut bytes.Buffer
		_ = execute(args, &out, &errOut, deps)
		if calls != 0 {
			t.Fatalf("%v reached probe %d times", args, calls)
		}
	}
}

func TestExecuteContextCancellationReachesProbe(t *testing.T) {
	server := clients.Server{Name: "alpha", Source: clients.Source{Client: "client"}, Transport: "stdio", Command: "safe-command"}
	probeCanceled := false
	ctx, cancel := context.WithCancel(context.Background())
	deps := testDependencies{
		load:  func() ([]clients.Server, []diag.Finding) { return []clients.Server{server}, nil },
		input: strings.NewReader(""), interactive: func(io.Reader) bool { return false },
		ci: func() bool { return false },
		probe: func(ctx context.Context, _ clients.Server, _ probe.Options) probe.Result {
			cancel()
			<-ctx.Done()
			probeCanceled = true
			return probe.Result{Error: &probe.Error{Kind: probe.ErrorTimeout, Stage: probe.StageDiscover}}
		},
	}
	defer cancel()
	var out, errOut bytes.Buffer
	_ = executeContext(ctx, []string{"test", "--yes", "client:alpha"}, &out, &errOut, deps)
	if !probeCanceled {
		t.Fatal("cancelled command context did not reach protocol probe")
	}
}

func TestExecutable(t *testing.T) {
	dir := t.TempDir()
	execPath := filepath.Join(dir, "executable")
	plainPath := filepath.Join(dir, "plain")
	for path, mode := range map[string]os.FileMode{execPath: 0o755, plainPath: 0o644} {
		if err := os.WriteFile(path, []byte("not run"), mode); err != nil {
			t.Fatal(err)
		}
	}

	if runtime.GOOS == "windows" {
		for _, path := range []string{execPath, plainPath, filepath.Join(dir, "missing")} {
			if !executable(path) {
				t.Errorf("executable(%q) = false on windows", path)
			}
		}
		return
	}
	if !executable(execPath) {
		t.Errorf("executable(%q) = false", execPath)
	}
	if executable(plainPath) {
		t.Errorf("executable(%q) = true", plainPath)
	}
	if executable(filepath.Join(dir, "missing")) {
		t.Error("missing path is executable")
	}
}

func TestOSChecksEnv(t *testing.T) {
	env := osChecksEnv()
	if env.GOOS != runtime.GOOS {
		t.Errorf("GOOS = %q, want %q", env.GOOS, runtime.GOOS)
	}
	if env.LookupEnv == nil || env.Stat == nil || env.Lstat == nil || env.Executable == nil {
		t.Fatal("nil function in osChecksEnv")
	}
	if osNet().Dial == nil {
		t.Fatal("nil Dial in osNet")
	}
}

func TestValidateHelpDocumentsEndpoints(t *testing.T) {
	code, out, errw := run("validate", "--help")
	if code != 0 || errw != "" || !strings.Contains(out, "--endpoints") || !strings.Contains(out, "no request") {
		t.Errorf("code=%d out=%q err=%q", code, out, errw)
	}
}
