package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
	"github.com/alestormoody/mcp-doctor/internal/probe"
)

func testServer(client, name, transport string) clients.Server {
	return clients.Server{
		Name: name, Source: clients.Source{Client: client}, Transport: transport,
		Command: "safe-command", Args: []diag.Secret{diag.NewSecret("CANARYARG")},
		Env:     map[string]diag.Secret{"TOKEN": diag.NewSecret("CANARYENV")},
		Headers: map[string]diag.Secret{"Authorization": diag.NewSecret("CANARYHEADER")},
		URL:     diag.NewSecret("https://user:CANARYUSER@example.test/CANARYPATH?q=CANARYQUERY"),
	}
}

func runTestCmd(t *testing.T, deps testDependencies, args ...string) (int, string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	exit := 0
	cmd := newTestCmd(&exit, deps)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return exit, out.String(), errOut.String(), err
}

func testDeps(servers []clients.Server, input io.Reader, interactive bool, calls *int) testDependencies {
	return testDependencies{
		load:        func() ([]clients.Server, []diag.Finding) { return servers, nil },
		input:       input,
		interactive: func(io.Reader) bool { return interactive },
		ci:          func() bool { return false },
		probe: func(_ context.Context, _ clients.Server, _ probe.Options) probe.Result {
			*calls++
			return probe.Result{Era: probe.EraModern, ProtocolVersion: probe.ModernVersion}
		},
	}
}

func TestTestSelectorRejectsUnsafeTargetsBeforeAuthority(t *testing.T) {
	base := testServer("claude-code", "alpha", "stdio")
	ambiguous := base
	disabled := testServer("claude-code", "disabled", "stdio")
	disabled.Disabled = true
	shadowed := testServer("claude-code", "shadowed", "stdio")
	shadowed.Shadowed = true
	servers := []clients.Server{base, ambiguous, disabled, shadowed}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"none", nil},
		{"malformed", []string{"alpha"}},
		{"empty-client", []string{":alpha"}},
		{"empty-server", []string{"claude-code:"}},
		{"unknown", []string{"claude-code:missing"}},
		{"later-unknown", []string{"claude-code:disabled", "claude-code:missing"}},
		{"ambiguous", []string{"claude-code:alpha"}},
		{"duplicate", []string{"claude-code:disabled", "claude-code:disabled"}},
		{"disabled", []string{"claude-code:disabled"}},
		{"shadowed", []string{"claude-code:shadowed"}},
		{"bad-timeout", []string{"--timeout", "0s", "claude-code:disabled"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, out, errOut, err := runTestCmd(t, testDeps(servers, strings.NewReader("yes\n"), true, &calls), tc.args...)
			if err == nil || calls != 0 {
				t.Fatalf("err=%v probe calls=%d, want error and zero authority", err, calls)
			}
			if strings.Contains(out+errOut+err.Error(), "CANARY") {
				t.Fatalf("selector failure leaked a secret: out=%q err=%q execute=%q", out, errOut, err)
			}
		})
	}
}

func TestTestConsentAcceptsAffirmativeInput(t *testing.T) {
	for _, answer := range []string{"y\n", "YES\n"} {
		calls := 0
		deps := testDeps([]clients.Server{testServer("claude-code", "alpha", "stdio")}, strings.NewReader(answer), true, &calls)
		_, _, _, err := runTestCmd(t, deps, "claude-code:alpha")
		if err != nil || calls != 1 {
			t.Errorf("answer=%q err=%v calls=%d", answer, err, calls)
		}
	}
}

func TestTestConsentDenialsHaveZeroAuthority(t *testing.T) {
	server := testServer("claude-code", "alpha", "stdio")
	for _, tc := range []struct {
		name        string
		input       io.Reader
		interactive bool
		ci          string
	}{
		{"decline", strings.NewReader("no\n"), true, ""},
		{"empty-defaults-no", strings.NewReader("\n"), true, ""},
		{"closed", &errorReader{err: io.EOF}, true, ""},
		{"read-error", &errorReader{err: errors.New("CANARYREAD")}, true, ""},
		{"non-tty", strings.NewReader("yes\n"), false, ""},
		{"ci", strings.NewReader("yes\n"), true, "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			deps := testDeps([]clients.Server{server}, tc.input, tc.interactive, &calls)
			deps.ci = func() bool { return tc.ci != "" }
			_, out, errOut, err := runTestCmd(t, deps, "claude-code:alpha")
			if err == nil || calls != 0 {
				t.Fatalf("err=%v probe calls=%d, want denial and zero authority", err, calls)
			}
			if strings.Contains(out+errOut+err.Error(), "CANARY") {
				t.Fatalf("denial leaked a secret: out=%q err=%q execute=%q", out, errOut, err)
			}
		})
	}
}

func TestTestConsentIsPerServerAndImmediatelyPrecedesProbe(t *testing.T) {
	servers := []clients.Server{testServer("claude-code", "one", "stdio"), testServer("cursor", "two", "http")}
	var events []string
	deps := testDeps(servers, strings.NewReader("y\nyes\n"), true, new(int))
	deps.confirm = func(_ context.Context, _ io.Reader, out io.Writer) (bool, error) {
		events = append(events, "prompt")
		_, _ = io.WriteString(out, "Authorize? [y/N]: ")
		return true, nil
	}
	deps.probe = func(_ context.Context, server clients.Server, _ probe.Options) probe.Result {
		events = append(events, "probe:"+server.Name)
		return probe.Result{Era: probe.EraModern, ProtocolVersion: probe.ModernVersion}
	}
	_, _, _, err := runTestCmd(t, deps, "claude-code:one", "cursor:two")
	if err != nil {
		t.Fatal(err)
	}
	want := "prompt,probe:one,prompt,probe:two"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("events=%q, want %q", got, want)
	}
}

func TestConfirmTestTargetCancellation(t *testing.T) {
	reader, writer := io.Pipe()
	defer func() { _ = reader.Close(); _ = writer.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	authorized, err := confirmTestTarget(ctx, reader, &out)
	if err == nil || authorized {
		t.Fatalf("authorized/error = %t / %v", authorized, err)
	}
}

func TestTestCommandYesAndSafeRendering(t *testing.T) {
	stdio := testServer("claude-code", "local", "stdio")
	http := testServer("cursor", "remote", "http")
	calls := 0
	deps := testDeps([]clients.Server{stdio, http}, &errorReader{err: errors.New("must not read")}, false, &calls)
	deps.ci = func() bool { return true }
	deps.probe = func(_ context.Context, _ clients.Server, options probe.Options) probe.Result {
		calls++
		if options.OverallTimeout != 7*time.Second {
			t.Errorf("timeout=%s", options.OverallTimeout)
		}
		return probe.Result{
			Era: probe.EraModern, ProtocolVersion: probe.ModernVersion,
			Capabilities: probe.Capabilities{Tools: true, Resources: true},
			Lists:        []probe.ListOutcome{{Method: probe.MethodToolsList, Count: 2, More: true}, {Method: probe.MethodResourcesList, Error: &probe.Error{Kind: probe.ErrorRPC, Stage: probe.StageResourcesList}}},
		}
	}
	code, out, errOut, err := runTestCmd(t, deps, "--yes", "--timeout", "7s", "claude-code:local", "cursor:remote")
	if err != nil || code == 0 || calls != 2 {
		t.Fatalf("code=%d calls=%d err=%v", code, calls, err)
	}
	for _, want := range []string{"claude-code", "local", "stdio", "safe-command", "cursor", "remote", "http", "https://example.test/…", probe.ModernVersion, "tools", "resources", "2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"CANARYARG", "CANARYENV", "CANARYHEADER", "CANARYUSER", "CANARYPATH", "CANARYQUERY"} {
		if strings.Contains(out+errOut, forbidden) {
			t.Errorf("output leaked %q:\n%s\n%s", forbidden, out, errOut)
		}
	}
}

func TestTestCommandReportsPrimaryAndCleanupFailures(t *testing.T) {
	server := testServer("claude-code", "local", "stdio")
	calls := 0
	deps := testDeps([]clients.Server{server}, strings.NewReader(""), false, &calls)
	deps.probe = func(context.Context, clients.Server, probe.Options) probe.Result {
		calls++
		return probe.Result{
			Error:        &probe.Error{Kind: probe.ErrorTimeout, Stage: probe.StageDiscover},
			CleanupError: &probe.Error{Kind: probe.ErrorCleanup, Stage: probe.StageCleanup},
		}
	}
	code, out, _, err := runTestCmd(t, deps, "--yes", "claude-code:local")
	if err != nil || code == 0 || calls != 1 {
		t.Fatalf("code=%d calls=%d err=%v", code, calls, err)
	}
	if !strings.Contains(out, "MCP_PROT_003") || !strings.Contains(out, "MCP_PROC_001") {
		t.Fatalf("primary and cleanup findings not both rendered:\n%s", out)
	}
}

func TestTestCommandReportsListAndCleanupFailures(t *testing.T) {
	server := testServer("claude-code", "local", "stdio")
	calls := 0
	deps := testDeps([]clients.Server{server}, strings.NewReader(""), false, &calls)
	deps.probe = func(context.Context, clients.Server, probe.Options) probe.Result {
		calls++
		return probe.Result{
			Era: probe.EraModern, ProtocolVersion: probe.ModernVersion,
			Lists:        []probe.ListOutcome{{Method: probe.MethodToolsList, Error: &probe.Error{Kind: probe.ErrorTimeout, Stage: probe.StageToolsList}}},
			CleanupError: &probe.Error{Kind: probe.ErrorCleanup, Stage: probe.StageCleanup},
		}
	}
	code, out, _, err := runTestCmd(t, deps, "--yes", "claude-code:local")
	if err != nil || code == 0 || calls != 1 {
		t.Fatalf("code=%d calls=%d err=%v", code, calls, err)
	}
	if !strings.Contains(out, "MCP_PROT_003") || !strings.Contains(out, "MCP_PROC_001") {
		t.Fatalf("list and cleanup findings not both rendered:\n%s", out)
	}
}

func TestTestCommandHelpStatesAuthority(t *testing.T) {
	calls := 0
	_, out, _, err := runTestCmd(t, testDeps(nil, strings.NewReader(""), false, &calls), "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"client-id>:<server-name", "--yes", "started/contacted"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q:\n%s", want, out)
		}
	}
	if calls != 0 {
		t.Fatalf("help called probe %d times", calls)
	}
}

type errorReader struct{ err error }

func (r *errorReader) Read([]byte) (int, error) { return 0, r.err }
