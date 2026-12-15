package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
	"github.com/alestormoody/mcp-doctor/internal/probe"
)

type testDependencies struct {
	load        func() ([]clients.Server, []diag.Finding)
	input       io.Reader
	interactive func(io.Reader) bool
	ci          func() bool
	confirm     func(context.Context, io.Reader, io.Writer) (bool, error)
	probe       func(context.Context, clients.Server, probe.Options) probe.Result
}

func productionTestDependencies() testDependencies {
	return testDependencies{
		load: func() ([]clients.Server, []diag.Finding) {
			_, servers, findings := clients.Load(discoverEnv())
			return servers, findings
		},
		input:       os.Stdin,
		interactive: terminalInput,
		ci: func() bool {
			_, present := os.LookupEnv("CI")
			return present
		},
		confirm: confirmTestTarget,
		probe:   probe.Probe,
	}
}

func terminalInput(input io.Reader) bool {
	file, ok := input.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func confirmTestTarget(ctx context.Context, input io.Reader, output io.Writer) (bool, error) {
	if _, err := fmt.Fprint(output, "Start/contact this selected server? [y/N]: "); err != nil {
		return false, err
	}
	reader, ok := input.(*bufio.Reader)
	if !ok {
		reader = bufio.NewReader(input)
	}
	type answerResult struct {
		answer string
		err    error
	}
	result := make(chan answerResult, 1)
	go func() {
		answer, err := reader.ReadString('\n')
		result <- answerResult{answer: answer, err: err}
	}()
	var answer string
	select {
	case <-ctx.Done():
		return false, fmt.Errorf("authorization canceled")
	case read := <-result:
		if read.err != nil {
			return false, fmt.Errorf("authorization input unavailable")
		}
		answer = read.answer
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

func newTestCmd(exit *int, deps testDependencies) *cobra.Command {
	if deps.confirm == nil {
		deps.confirm = confirmTestTarget
	}
	var (
		yes     bool
		timeout time.Duration
	)
	cmd := &cobra.Command{
		Use:   "test [--yes] [--timeout 30s] <client-id>:<server-name>...",
		Short: "Run a consent-gated protocol test for explicitly named MCP servers",
		Long: "Run a bounded MCP handshake and first-page listing test for exact client/server selectors.\n\n" +
			"Each selected server is shown and must be authorized immediately before it is started/contacted.\n" +
			"Arguments, environment values, headers and sensitive URL components are never shown.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout <= 0 {
				return fmt.Errorf("timeout must be greater than zero")
			}
			selected, loadFindings, err := resolveTestSelectors(deps.load, args)
			if err != nil {
				return err
			}
			if !yes {
				if deps.ci() {
					return fmt.Errorf("interactive authorization is unavailable in CI; use --yes for the explicitly named selectors")
				}
				if !deps.interactive(deps.input) {
					return fmt.Errorf("interactive authorization requires a terminal; use --yes for the explicitly named selectors")
				}
			}

			input := bufio.NewReader(deps.input)
			findings := append([]diag.Finding(nil), loadFindings...)
			for _, server := range selected {
				if cmd.Context().Err() != nil {
					return fmt.Errorf("protocol test canceled")
				}
				if err := renderTestTarget(cmd.OutOrStdout(), server); err != nil {
					return err
				}
				if !yes {
					authorized, promptErr := deps.confirm(cmd.Context(), input, cmd.OutOrStdout())
					if promptErr != nil {
						return promptErr
					}
					if !authorized {
						return fmt.Errorf("authorization declined for %s:%s", server.Source.Client, server.Name)
					}
				}

				options := probe.DefaultOptions()
				options.OverallTimeout = timeout
				result := deps.probe(cmd.Context(), server, options)
				probeFindings, renderErr := renderTestResult(cmd.OutOrStdout(), server, result)
				if renderErr != nil {
					return renderErr
				}
				findings = append(findings, probeFindings...)
			}
			if err := renderFindings(cmd.OutOrStdout(), loadFindings); err != nil {
				return err
			}
			*exit = diag.ExitCode(findings)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "authorize every explicitly named selected server to be started/contacted")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Second, "overall timeout for each selected server test")
	return cmd
}

func resolveTestSelectors(load func() ([]clients.Server, []diag.Finding), selectors []string) ([]clients.Server, []diag.Finding, error) {
	seen := make(map[string]struct{}, len(selectors))
	parsed := make([][2]string, 0, len(selectors))
	for _, selector := range selectors {
		client, server, ok := strings.Cut(selector, ":")
		if !ok || client == "" || server == "" {
			return nil, nil, fmt.Errorf("invalid selector %q: want <client-id>:<server-name>", selector)
		}
		if _, duplicate := seen[selector]; duplicate {
			return nil, nil, fmt.Errorf("duplicate selector %q", selector)
		}
		seen[selector] = struct{}{}
		parsed = append(parsed, [2]string{client, server})
	}

	servers, findings := load()
	selected := make([]clients.Server, 0, len(parsed))
	for index, selector := range parsed {
		matches := make([]clients.Server, 0, 1)
		for _, server := range servers {
			if server.Source.Client == selector[0] && server.Name == selector[1] {
				matches = append(matches, server)
			}
		}
		switch len(matches) {
		case 0:
			return nil, nil, fmt.Errorf("unknown selector %q", selectors[index])
		case 1:
		default:
			return nil, nil, fmt.Errorf("ambiguous selector %q", selectors[index])
		}
		server := matches[0]
		if server.Disabled {
			return nil, nil, fmt.Errorf("selector %q is disabled", selectors[index])
		}
		if server.Shadowed {
			return nil, nil, fmt.Errorf("selector %q is shadowed", selectors[index])
		}
		if server.Transport != "stdio" && server.Transport != "http" {
			return nil, nil, fmt.Errorf("selector %q uses unsupported transport %q", selectors[index], server.Transport)
		}
		selected = append(selected, server)
	}
	return selected, findings, nil
}

func renderTestTarget(out io.Writer, server clients.Server) error {
	if _, err := fmt.Fprintf(out, "\nSelected: %s:%s\nTransport: %s\n", server.Source.Client, server.Name, server.Transport); err != nil {
		return err
	}
	if server.Transport == "stdio" {
		_, err := fmt.Fprintf(out, "Command: %s\nArguments and environment will be used but are hidden.\n", server.Command)
		return err
	}
	_, err := fmt.Fprintf(out, "Endpoint: %s\nHeaders will be used but are hidden.\n", clients.RedactURL(server.URL.Reveal()))
	return err
}

func renderTestResult(out io.Writer, server clients.Server, result probe.Result) ([]diag.Finding, error) {
	if result.Error != nil {
		findings := []diag.Finding{probeFinding(server, result.Error)}
		if result.CleanupError != nil {
			findings = append(findings, probeFinding(server, result.CleanupError))
		}
		return findings, writeFindings(out, findings)
	}
	if _, err := fmt.Fprintf(out, "Protocol: %s (%s)\n", result.ProtocolVersion, result.Era); err != nil {
		return nil, err
	}
	capabilities := make([]string, 0, 3)
	if result.Capabilities.Tools {
		capabilities = append(capabilities, "tools")
	}
	if result.Capabilities.Resources {
		capabilities = append(capabilities, "resources")
	}
	if result.Capabilities.Prompts {
		capabilities = append(capabilities, "prompts")
	}
	if len(capabilities) == 0 {
		capabilities = append(capabilities, "none")
	}
	if _, err := fmt.Fprintf(out, "Capabilities: %s\n", strings.Join(capabilities, ", ")); err != nil {
		return nil, err
	}

	findings := make([]diag.Finding, 0)
	for _, list := range result.Lists {
		if list.Error != nil {
			finding := probeFinding(server, list.Error)
			findings = append(findings, finding)
			if err := writeFindings(out, []diag.Finding{finding}); err != nil {
				return findings, err
			}
			continue
		}
		more := ""
		if list.More {
			more = "; more pages advertised"
		}
		if _, err := fmt.Fprintf(out, "%s: %d items on first page%s\n", list.Method, list.Count, more); err != nil {
			return findings, err
		}
	}
	if result.CleanupError != nil {
		finding := probeFinding(server, result.CleanupError)
		findings = append(findings, finding)
		if err := writeFindings(out, []diag.Finding{finding}); err != nil {
			return findings, err
		}
	}
	return findings, nil
}

func probeFinding(server clients.Server, probeErr *probe.Error) diag.Finding {
	code := "MCP_PROT_002"
	resolution := "Check that the selected server stays available for the protocol test."
	switch probeErr.Kind {
	case probe.ErrorStart:
		code, resolution = "MCP_PROT_001", "Check the configured executable, arguments and working directory, then try again."
	case probe.ErrorTimeout:
		code, resolution = "MCP_PROT_003", "Check the server for a hang, or retry with a longer test timeout."
	case probe.ErrorMalformed:
		code, resolution = "MCP_PROT_004", "Update or fix the server so it returns valid MCP JSON-RPC messages."
	case probe.ErrorHandshake:
		code, resolution = "MCP_PROT_005", "Use a server that supports a compatible MCP protocol version and handshake."
	case probe.ErrorRPC:
		code, resolution = "MCP_PROT_006", "Check the server logs and fix the operation reported by the JSON-RPC code."
	case probe.ErrorAuth:
		code, resolution = "MCP_AUTH_001", "Configure valid credentials for the selected endpoint and try again."
	case probe.ErrorCleanup:
		code, resolution = "MCP_PROC_001", "Stop the remaining server process tree before retrying the test."
	case probe.ErrorTransport:
		// The defaults above are the transport diagnostic.
	}
	info, ok := diag.Lookup(code)
	if !ok {
		panic("unregistered protocol finding: " + code)
	}
	message := info.Title + " at " + string(probeErr.Stage)
	if probeErr.RPCCode != nil {
		message += fmt.Sprintf(" (JSON-RPC code %d)", *probeErr.RPCCode)
	}
	return diag.Finding{
		Code: code, Category: info.Category, Severity: info.DefaultSeverity,
		Client: server.Source.Client, Server: server.Name,
		Source: server.Source.Client + ":" + server.Name, Message: message, Resolution: resolution,
	}
}
