package checks

import (
	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

// envFindings is filled by the environment-variable checks plan.
func envFindings(_ Env, _ clients.Server) []diag.Finding { return nil }
