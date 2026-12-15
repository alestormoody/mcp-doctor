package diag

import (
	"errors"
	"fmt"
	"regexp"
)

// Severity is the seriousness of a Finding.
type Severity string

// The six severities a Finding may carry.
const (
	SeverityPass     Severity = "pass"
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityError    Severity = "error"
	SeverityCritical Severity = "critical"
	SeveritySkipped  Severity = "skipped"
)

// Valid reports whether s is one of the six defined severities.
func (s Severity) Valid() bool {
	switch s {
	case SeverityPass, SeverityInfo, SeverityWarning, SeverityError, SeverityCritical, SeveritySkipped:
		return true
	}
	return false
}

// CodeInfo describes one registered finding code.
type CodeInfo struct {
	Code            string
	Category        string
	Title           string
	DefaultSeverity Severity
}

// Finding is one diagnostic result.
type Finding struct {
	Code       string   `json:"code"`
	Category   string   `json:"category"`
	Severity   Severity `json:"severity"`
	Message    string   `json:"message"`
	Client     string   `json:"client,omitempty"`
	Server     string   `json:"server,omitempty"`
	Source     string   `json:"source,omitempty"` // file[:line:col]; may become a struct before the JSON schema is frozen
	Resolution string   `json:"resolution,omitempty"`
	Fixable    bool     `json:"fixable"`
}

// registry is the single source of truth for finding codes. Append-only: never remove, renumber or reuse a code; record each new code in testdata/codes.txt.
var registry = []CodeInfo{
	{Code: "MCP_DISC_001", Category: "discovery", Title: "Config file cannot be read", DefaultSeverity: SeverityWarning},
	{Code: "MCP_DISC_002", Category: "discovery", Title: "Config location cannot be resolved", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PARSE_001", Category: "parse", Title: "Config file has a syntax error", DefaultSeverity: SeverityError},
	{Code: "MCP_PARSE_002", Category: "parse", Title: "Config file has an invalid structure", DefaultSeverity: SeverityError},
	{Code: "MCP_PARSE_003", Category: "parse", Title: "Server has neither a command nor a URL", DefaultSeverity: SeverityError},
	{Code: "MCP_PARSE_004", Category: "parse", Title: "Duplicate key", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PARSE_005", Category: "parse", Title: "Unknown or unsupported field in a server entry", DefaultSeverity: SeverityInfo},
	{Code: "MCP_PARSE_006", Category: "parse", Title: "Comments or trailing commas in a plain JSON file", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PARSE_007", Category: "parse", Title: "Config file too large to parse", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PARSE_008", Category: "parse", Title: "Transport type conflicts with the fields", DefaultSeverity: SeverityError},
	{Code: "MCP_PARSE_009", Category: "parse", Title: "Undefined input reference", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PARSE_010", Category: "parse", Title: "File starts with a byte order mark", DefaultSeverity: SeverityInfo},
	{Code: "MCP_DEP_001", Category: "dependency", Title: "Command not found", DefaultSeverity: SeverityError},
	{Code: "MCP_DEP_002", Category: "dependency", Title: "Command is not executable", DefaultSeverity: SeverityError},
	{Code: "MCP_DEP_003", Category: "dependency", Title: "Command found in the shell but not on the client's PATH", DefaultSeverity: SeverityWarning},
	{Code: "MCP_DEP_004", Category: "dependency", Title: "Runtime needed by the command is missing", DefaultSeverity: SeverityError},
	{Code: "MCP_DEP_005", Category: "dependency", Title: "Command path is relative", DefaultSeverity: SeverityWarning},
	{Code: "MCP_DEP_006", Category: "dependency", Title: "Command is a Windows Store app alias", DefaultSeverity: SeverityWarning},
	{Code: "MCP_DEP_007", Category: "dependency", Title: "Working directory does not exist or is not a directory", DefaultSeverity: SeverityError},
	{Code: "MCP_DEP_008", Category: "dependency", Title: "Command may be found only through a relative PATH entry", DefaultSeverity: SeverityWarning},
	{Code: "MCP_ENV_001", Category: "environment", Title: "Referenced environment variable is not set", DefaultSeverity: SeverityError},
	{Code: "MCP_ENV_002", Category: "environment", Title: "Variable listed for forwarding is not set", DefaultSeverity: SeverityWarning},
	{Code: "MCP_ENV_003", Category: "environment", Title: "envFile does not exist", DefaultSeverity: SeverityWarning},
	{Code: "MCP_ENV_004", Category: "environment", Title: "Variable is set in this shell but may not reach the client", DefaultSeverity: SeverityWarning},
	{Code: "MCP_NET_001", Category: "network", Title: "Endpoint host cannot be resolved", DefaultSeverity: SeverityWarning},
	{Code: "MCP_NET_002", Category: "network", Title: "Endpoint refuses the connection", DefaultSeverity: SeverityWarning},
	{Code: "MCP_NET_003", Category: "network", Title: "Endpoint did not answer in time", DefaultSeverity: SeverityWarning},
	{Code: "MCP_NET_004", Category: "network", Title: "TLS handshake with the endpoint failed", DefaultSeverity: SeverityWarning},
	{Code: "MCP_NET_005", Category: "network", Title: "Endpoint port is invalid", DefaultSeverity: SeverityWarning},
	{Code: "MCP_PROT_001", Category: "protocol", Title: "Server could not be started", DefaultSeverity: SeverityError},
	{Code: "MCP_PROT_002", Category: "protocol", Title: "Protocol transport failed", DefaultSeverity: SeverityError},
	{Code: "MCP_PROT_003", Category: "protocol", Title: "Protocol request timed out", DefaultSeverity: SeverityError},
	{Code: "MCP_PROT_004", Category: "protocol", Title: "Server response is not MCP-conformant", DefaultSeverity: SeverityError},
	{Code: "MCP_PROT_005", Category: "protocol", Title: "Protocol handshake failed", DefaultSeverity: SeverityError},
	{Code: "MCP_PROT_006", Category: "protocol", Title: "Server returned a JSON-RPC error", DefaultSeverity: SeverityError},
	{Code: "MCP_AUTH_001", Category: "authentication", Title: "Endpoint requires authentication", DefaultSeverity: SeverityError},
	{Code: "MCP_PROC_001", Category: "process", Title: "Server process cleanup failed", DefaultSeverity: SeverityError},
}

var codePattern = regexp.MustCompile(`^MCP_[A-Z]+_[0-9]{3}$`)

// Lookup returns the registry entry for code.
func Lookup(code string) (CodeInfo, bool) {
	for _, c := range registry {
		if c.Code == code {
			return c, true
		}
	}
	return CodeInfo{}, false
}

// checkRegistry rejects duplicate or malformed codes and incomplete entries.
func checkRegistry(entries []CodeInfo) error {
	seen := map[string]bool{}
	var errs []error
	for _, c := range entries {
		if seen[c.Code] {
			errs = append(errs, fmt.Errorf("duplicate code %q", c.Code))
		}
		seen[c.Code] = true
		if !codePattern.MatchString(c.Code) {
			errs = append(errs, fmt.Errorf("code %q does not match %s", c.Code, codePattern))
		}
		if !c.DefaultSeverity.Valid() {
			errs = append(errs, fmt.Errorf("code %q has invalid default severity %q", c.Code, c.DefaultSeverity))
		}
		if c.Category == "" || c.Title == "" {
			errs = append(errs, fmt.Errorf("code %q needs a category and a title", c.Code))
		}
	}
	return errors.Join(errs...)
}

// Validate checks f against the registry.
func (f Finding) Validate() error {
	info, ok := Lookup(f.Code)
	if !ok {
		return fmt.Errorf("unknown finding code %q", f.Code)
	}
	if f.Category != info.Category {
		return fmt.Errorf("finding code %q has category %q, registry says %q", f.Code, f.Category, info.Category)
	}
	if !f.Severity.Valid() {
		return fmt.Errorf("finding code %q has invalid severity %q", f.Code, f.Severity)
	}
	return nil
}
