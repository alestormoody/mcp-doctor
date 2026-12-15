package diag

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func TestRegistryValid(t *testing.T) {
	if err := checkRegistry(registry); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRegistry(t *testing.T) {
	ok := CodeInfo{Code: "MCP_CONFIG_001", Category: "config", Title: "t", DefaultSeverity: SeverityError}
	with := func(f func(*CodeInfo)) CodeInfo { c := ok; f(&c); return c }
	cases := []struct {
		name    string
		entries []CodeInfo
		wantErr bool
	}{
		{"valid", []CodeInfo{ok, with(func(c *CodeInfo) { c.Code = "MCP_CONFIG_002" })}, false},
		{"empty", nil, false},
		{"duplicate", []CodeInfo{ok, ok}, true},
		{"lowercase", []CodeInfo{with(func(c *CodeInfo) { c.Code = "mcp_config_001" })}, true},
		{"short number", []CodeInfo{with(func(c *CodeInfo) { c.Code = "MCP_CONFIG_01" })}, true},
		{"no prefix", []CodeInfo{with(func(c *CodeInfo) { c.Code = "CONFIG_001" })}, true},
		{"bad severity", []CodeInfo{with(func(c *CodeInfo) { c.DefaultSeverity = "fatal" })}, true},
		{"empty category", []CodeInfo{with(func(c *CodeInfo) { c.Category = "" })}, true},
		{"empty title", []CodeInfo{with(func(c *CodeInfo) { c.Title = "" })}, true},
	}
	for _, c := range cases {
		if err := checkRegistry(c.entries); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}

// TestRegistryGolden keeps the registry append-only: codes.txt records every code ever shipped.
func TestRegistryGolden(t *testing.T) {
	f, err := os.Open("testdata/codes.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	recorded := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		recorded[line] = true
		if _, ok := Lookup(line); !ok {
			t.Errorf("code %s is in testdata/codes.txt but not in the registry (codes are append-only)", line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for _, c := range registry {
		if !recorded[c.Code] {
			t.Errorf("code %s is in the registry but not recorded in testdata/codes.txt", c.Code)
		}
	}
}

func TestSeverityValid(t *testing.T) {
	for _, s := range []Severity{SeverityPass, SeverityInfo, SeverityWarning, SeverityError, SeverityCritical, SeveritySkipped} {
		if !s.Valid() {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []Severity{"", "fatal"} {
		if s.Valid() {
			t.Errorf("%q should be invalid", s)
		}
	}
}

func TestFindingValidate(t *testing.T) {
	saved := registry
	registry = []CodeInfo{{Code: "MCP_CONFIG_001", Category: "config", Title: "t", DefaultSeverity: SeverityError}}
	t.Cleanup(func() { registry = saved })

	ok := Finding{Code: "MCP_CONFIG_001", Category: "config", Severity: SeverityError, Message: "m"}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid finding: %v", err)
	}
	bad := map[string]Finding{
		"unknown code":      {Code: "MCP_CONFIG_999", Category: "config", Severity: SeverityError},
		"category mismatch": {Code: "MCP_CONFIG_001", Category: "runtime", Severity: SeverityError},
		"invalid severity":  {Code: "MCP_CONFIG_001", Category: "config", Severity: "fatal"},
	}
	for name, f := range bad {
		if err := f.Validate(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseCodes(t *testing.T) {
	want := map[string]Severity{
		"MCP_PARSE_001": SeverityError, "MCP_PARSE_002": SeverityError, "MCP_PARSE_003": SeverityError,
		"MCP_PARSE_004": SeverityWarning, "MCP_PARSE_005": SeverityInfo, "MCP_PARSE_006": SeverityWarning,
		"MCP_PARSE_007": SeverityWarning, "MCP_PARSE_008": SeverityError, "MCP_PARSE_009": SeverityWarning,
		"MCP_PARSE_010": SeverityInfo,
	}
	for code, sev := range want {
		c, ok := Lookup(code)
		if !ok || c.Category != "parse" || c.DefaultSeverity != sev || c.Title == "" {
			t.Errorf("%s: got %+v, %v; want category parse, severity %s", code, c, ok, sev)
		}
	}
}

func TestCheckCodes(t *testing.T) {
	cases := []struct {
		code, category, title string
		severity              Severity
	}{
		{"MCP_DEP_001", "dependency", "Command not found", SeverityError},
		{"MCP_DEP_002", "dependency", "Command is not executable", SeverityError},
		{"MCP_DEP_003", "dependency", "Command found in the shell but not on the client's PATH", SeverityWarning},
		{"MCP_DEP_004", "dependency", "Runtime needed by the command is missing", SeverityError},
		{"MCP_DEP_005", "dependency", "Command path is relative", SeverityWarning},
		{"MCP_DEP_006", "dependency", "Command is a Windows Store app alias", SeverityWarning},
		{"MCP_DEP_007", "dependency", "Working directory does not exist or is not a directory", SeverityError},
		{"MCP_DEP_008", "dependency", "Command may be found only through a relative PATH entry", SeverityWarning},
		{"MCP_ENV_001", "environment", "Referenced environment variable is not set", SeverityError},
		{"MCP_ENV_002", "environment", "Variable listed for forwarding is not set", SeverityWarning},
		{"MCP_ENV_003", "environment", "envFile does not exist", SeverityWarning},
		{"MCP_ENV_004", "environment", "Variable is set in this shell but may not reach the client", SeverityWarning},
		{"MCP_NET_001", "network", "Endpoint host cannot be resolved", SeverityWarning},
		{"MCP_NET_002", "network", "Endpoint refuses the connection", SeverityWarning},
		{"MCP_NET_003", "network", "Endpoint did not answer in time", SeverityWarning},
		{"MCP_NET_004", "network", "TLS handshake with the endpoint failed", SeverityWarning},
		{"MCP_NET_005", "network", "Endpoint port is invalid", SeverityWarning},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			got, ok := Lookup(tc.code)
			if !ok || got.Category != tc.category || got.Title != tc.title || got.DefaultSeverity != tc.severity {
				t.Errorf("Lookup(%q) = %+v, %v; want category %q, title %q, severity %q", tc.code, got, ok, tc.category, tc.title, tc.severity)
			}
		})
	}
}

func TestProtocolCodes(t *testing.T) {
	cases := []struct {
		code, category, title string
		severity              Severity
	}{
		{"MCP_PROT_001", "protocol", "Server could not be started", SeverityError},
		{"MCP_PROT_002", "protocol", "Protocol transport failed", SeverityError},
		{"MCP_PROT_003", "protocol", "Protocol request timed out", SeverityError},
		{"MCP_PROT_004", "protocol", "Server response is not MCP-conformant", SeverityError},
		{"MCP_PROT_005", "protocol", "Protocol handshake failed", SeverityError},
		{"MCP_PROT_006", "protocol", "Server returned a JSON-RPC error", SeverityError},
		{"MCP_AUTH_001", "authentication", "Endpoint requires authentication", SeverityError},
		{"MCP_PROC_001", "process", "Server process cleanup failed", SeverityError},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			got, ok := Lookup(tc.code)
			if !ok || got.Category != tc.category || got.Title != tc.title || got.DefaultSeverity != tc.severity {
				t.Errorf("Lookup(%q) = %+v, %v; want category %q, title %q, severity %q", tc.code, got, ok, tc.category, tc.title, tc.severity)
			}
		})
	}
}
