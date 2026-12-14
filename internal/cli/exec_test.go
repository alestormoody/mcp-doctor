package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
