package checks

import (
	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

// commandFindings is filled by the command dependency checks plan.
func commandFindings(_ Env, _ clients.Server) []diag.Finding { return nil }
