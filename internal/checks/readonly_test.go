package checks

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestChecksNoProcessNoWrite(t *testing.T) {
	forbiddenImports := []string{"os", "os/exec", "syscall", "net/http", "io/ioutil", "unsafe"}
	endpointImports := map[string]bool{"net": true, "crypto/tls": true, "crypto/x509": true}
	forbiddenText := []string{"exec.", "WriteFile", "os.Create", "Chmod"}
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			if slicesContains(forbiddenImports, name) {
				t.Errorf("%s imports forbidden package %q", path, name)
			}
			if endpointImports[name] && filepath.Base(path) != "endpoints.go" {
				t.Errorf("%s imports %q, allowed only in endpoints.go", path, name)
			}
		}
		src, err := os.ReadFile(path) // #nosec G304 -- package source selected by a fixed glob
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range forbiddenText {
			if strings.Contains(string(src), text) {
				t.Errorf("%s contains forbidden text %q", path, text)
			}
		}
	}
	if checked == 0 {
		t.Error("no production files found")
	}
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
