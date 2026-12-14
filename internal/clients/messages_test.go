package clients

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestParseMessagesCorpus(t *testing.T) {
	clients := make(map[string]Client, len(all))
	for _, client := range all {
		clients[client.ID] = client
	}
	cases := []struct {
		dir, id string
		format  Format
	}{
		{"claudecode", "claude-code", FormatJSON},
		{"claudedesktop", "claude-desktop", FormatJSON},
		{"codex", "codex", FormatTOML},
		{"cursor", "cursor", FormatJSON},
		{"vscode", "vscode", FormatJSONC},
	}
	wantCodes := map[string]bool{
		"MCP_PARSE_001": false,
		"MCP_PARSE_002": false,
		"MCP_PARSE_003": false,
		"MCP_PARSE_005": false,
		"MCP_PARSE_008": false,
	}
	files := 0
	for _, tc := range cases {
		client, ok := clients[tc.id]
		if !ok {
			t.Fatalf("client %q not found", tc.id)
		}
		paths, err := filepath.Glob(filepath.Join("testdata", tc.dir, "parse", "*"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			path, err := filepath.Abs(path)
			if err != nil {
				t.Fatal(err)
			}
			// #nosec G304 -- path is selected from the repository's fixed testdata corpus.
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			files++
			t.Run(tc.id+"/"+filepath.Base(path), func(t *testing.T) {
				dir := t.TempDir()
				env := Env{GOOS: runtime.GOOS, Home: dir, Cwd: dir, Getenv: func(string) string { return "" }}
				file := File{Candidate: Candidate{Scope: ScopeUser, Path: path, Format: tc.format}, Status: StatusFound}
				_, findings := client.parse(env, []Loaded{{File: file, Src: src}})
				for _, fd := range findings {
					if !strings.HasPrefix(fd.Code, "MCP_PARSE_") {
						continue
					}
					if _, ok := wantCodes[fd.Code]; ok {
						wantCodes[fd.Code] = true
					}
					r, _ := utf8.DecodeRuneInString(fd.Message)
					if !unicode.IsUpper(r) {
						t.Errorf("%s message does not start with upper case: %q", fd.Code, fd.Message)
					}
					if strings.Contains(strings.ToLower(fd.Message), "syntax error: syntax error") {
						t.Errorf("%s repeats the generic syntax message: %q", fd.Code, fd.Message)
					}
				}
			})
		}
	}
	if files < 20 {
		t.Errorf("parsed %d files, want at least 20", files)
	}
	for code, seen := range wantCodes {
		if !seen {
			t.Errorf("corpus produced no %s finding", code)
		}
	}
}
