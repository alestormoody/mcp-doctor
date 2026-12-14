package checks

import (
	"strings"
	"testing"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func TestEnvvRefs(t *testing.T) {
	ref := func(field, kind, name string, hasDefault bool) clients.VarRef {
		return clients.VarRef{Field: field, Kind: kind, Name: name, HasDefault: hasDefault}
	}
	tests := []struct {
		name       string
		client     string
		refs       []clients.VarRef
		vars       map[string]string
		wantCodes  []string
		wantSev    []diag.Severity
		wantText   []string
		forbidText []string
	}{
		{name: "claude code unset", client: "claude-code", refs: []clients.VarRef{ref("env.API_KEY", "env", "API_KEY", false)}, wantCodes: []string{"MCP_ENV_001"}, wantSev: []diag.Severity{diag.SeverityError}, wantText: []string{"API_KEY", "env.API_KEY"}},
		{name: "reference with default", client: "claude-code", refs: []clients.VarRef{ref("env.API_KEY", "env", "API_KEY", true)}},
		{name: "set empty", client: "claude-code", refs: []clients.VarRef{ref("env.API_KEY", "env", "API_KEY", false)}, vars: map[string]string{"API_KEY": ""}},
		{name: "claude code set", client: "claude-code", refs: []clients.VarRef{ref("env.API_KEY", "env", "API_KEY", false)}, vars: map[string]string{"API_KEY": "CANARY-VAL-1"}, forbidText: []string{"CANARY-VAL-1"}},
		{name: "codex forwarding unset", client: "codex", refs: []clients.VarRef{ref("env_vars[0]", "env", "NAME", false)}, wantCodes: []string{"MCP_ENV_002"}, wantSev: []diag.Severity{diag.SeverityWarning}, wantText: []string{"NAME", "env_vars[0]", "Codex will not forward it"}},
		{name: "codex forwarding set", client: "codex", refs: []clients.VarRef{ref("env_vars[0]", "env", "NAME", false)}, vars: map[string]string{"NAME": "CANARY-VAL-1"}, forbidText: []string{"CANARY-VAL-1"}},
		{name: "codex bearer unset", client: "codex", refs: []clients.VarRef{ref("bearer_token_env_var", "env", "TOKEN", false)}, wantCodes: []string{"MCP_ENV_001"}, wantSev: []diag.Severity{diag.SeverityError}, wantText: []string{"TOKEN", "bearer_token_env_var"}},
		{name: "codex header unset", client: "codex", refs: []clients.VarRef{ref("env_http_headers.X", "env", "TOKEN", false)}, wantCodes: []string{"MCP_ENV_001"}, wantSev: []diag.Severity{diag.SeverityError}, wantText: []string{"TOKEN", "env_http_headers.X"}},
		{name: "vscode unset", client: "vscode", refs: []clients.VarRef{ref("url", "env", "T", false)}, wantCodes: []string{"MCP_ENV_001"}, wantSev: []diag.Severity{diag.SeverityError}},
		{name: "vscode set", client: "vscode", refs: []clients.VarRef{ref("url", "env", "T", false)}, vars: map[string]string{"T": "CANARY-VAL-1"}, wantCodes: []string{"MCP_ENV_004"}, wantSev: []diag.Severity{diag.SeverityInfo}, wantText: []string{"T", "VS Code", "Dock, Start menu or desktop"}, forbidText: []string{"CANARY-VAL-1"}},
		{name: "cursor set", client: "cursor", refs: []clients.VarRef{ref("url", "env", "T", false)}, vars: map[string]string{"T": "CANARY-VAL-1"}, wantCodes: []string{"MCP_ENV_004"}, wantSev: []diag.Severity{diag.SeverityInfo}, wantText: []string{"Cursor"}, forbidText: []string{"CANARY-VAL-1"}},
		{name: "desktop set", client: "claude-desktop", refs: []clients.VarRef{ref("env.T", "env", "T", false)}, vars: map[string]string{"T": "CANARY-VAL-1"}, wantCodes: []string{"MCP_ENV_004"}, wantSev: []diag.Severity{diag.SeverityWarning}, wantText: []string{"Claude Desktop"}, forbidText: []string{"CANARY-VAL-1"}},
		{name: "codex set", client: "codex", refs: []clients.VarRef{ref("bearer_token_env_var", "env", "T", false)}, vars: map[string]string{"T": "CANARY-VAL-1"}},
		{name: "non env kinds", client: "vscode", refs: []clients.VarRef{ref("a", "input", "A", false), ref("b", "workspace", "B", false), ref("c", "userHome", "C", false), ref("d", "other", "D", false)}},
		{name: "duplicate name", client: "claude-code", refs: []clients.VarRef{ref("headers.A", "env", "T", false), ref("url", "env", "T", false)}, wantCodes: []string{"MCP_ENV_001"}, wantSev: []diag.Severity{diag.SeverityError}, wantText: []string{"headers.A"}, forbidText: []string{"referenced in url"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := srv(tc.client, "docs", "http", "")
			s.Refs = tc.refs
			s.Env = map[string]diag.Secret{"SECRET": diag.NewSecret("CANARY-ENV")}
			s.Headers = map[string]diag.Secret{"X-Secret": diag.NewSecret("CANARY-HEADER")}
			got := envFindings(fakeEnv("linux", tc.vars, nil), s)
			if codes := codesOf(got); !equalStrings(codes, tc.wantCodes) {
				t.Fatalf("codes = %v, want %v; findings: %+v", codes, tc.wantCodes, got)
			}
			for i, fd := range got {
				if fd.Severity != tc.wantSev[i] {
					t.Errorf("finding %d severity = %s, want %s", i, fd.Severity, tc.wantSev[i])
				}
				if err := fd.Validate(); err != nil {
					t.Errorf("finding %d invalid: %v", i, err)
				}
				if fd.Resolution == "" {
					t.Errorf("finding %d has no resolution", i)
				}
				joined := fd.Message + "\n" + fd.Resolution
				for _, text := range tc.wantText {
					if !strings.Contains(joined, text) {
						t.Errorf("finding %d does not contain %q: %q", i, text, joined)
					}
				}
				for _, text := range append(tc.forbidText, "CANARY-ENV", "CANARY-HEADER") {
					if strings.Contains(joined, text) {
						t.Errorf("finding %d leaks or contains forbidden text %q: %q", i, text, joined)
					}
				}
			}
		})
	}
}

func TestEnvvRun(t *testing.T) {
	makeServer := func(name string) clients.Server {
		s := srv("vscode", name, "http", "")
		s.Refs = []clients.VarRef{{Field: "url", Kind: "env", Name: "TOKEN"}}
		return s
	}
	active := makeServer("active")
	disabled := makeServer("disabled")
	disabled.Disabled = true
	shadowed := makeServer("shadowed")
	shadowed.Shadowed = true
	sdk := makeServer("sdk")
	sdk.Transport = "sdk"
	got := Run(fakeEnv("linux", nil, nil), []clients.Server{active, disabled, shadowed, sdk})
	var envCodes []string
	for _, fd := range got {
		if strings.HasPrefix(fd.Code, "MCP_ENV_") {
			envCodes = append(envCodes, fd.Code)
		}
	}
	if !equalStrings(envCodes, []string{"MCP_ENV_001"}) {
		t.Fatalf("environment codes = %v, want [MCP_ENV_001]; findings: %+v", envCodes, got)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
