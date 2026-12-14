package checks

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

func epServer(name, transport, rawURL string) clients.Server {
	s := srv("codex", name, transport, "")
	s.URL = diag.NewSecret(rawURL)
	return s
}

func TestEpTargets(t *testing.T) {
	servers := []clients.Server{
		epServer("http", "http", "http://h.example"),
		epServer("https", "http", "https://h.example/x?t=1"),
		epServer("ws", "ws", "ws://ws.example"),
		epServer("wss", "ws", "wss://wss.example"),
		epServer("upper", "http", "HTTPS://H.example:8443"),
		epServer("ipv6", "http", "http://[::1]:9"),
		epServer("duplicate", "sse", "https://h.example/other"),
		epServer("same-port-tcp", "http", "http://same.example:443"),
		epServer("same-port-tls", "http", "https://same.example:443"),
		epServer("ftp", "http", "ftp://h.example"),
		epServer("bad", "http", "not a url"),
		epServer("ref", "http", "https://${HOST}"),
		epServer("stdio", "stdio", "https://stdio.example"),
		epServer("disabled", "http", "https://disabled.example"),
		epServer("shadowed", "http", "https://shadowed.example"),
		epServer("sdk", "sdk", "https://sdk.example"),
	}
	servers[11].Refs = []clients.VarRef{{Field: "url", Kind: "env", Name: "HOST"}}
	servers[13].Disabled = true
	servers[14].Shadowed = true

	var mu sync.Mutex
	var addrs []string
	dial := func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" {
			t.Errorf("network = %q, want tcp", network)
		}
		mu.Lock()
		addrs = append(addrs, addr)
		mu.Unlock()
		return nil, &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	}

	got := Endpoints(context.Background(), Env{}, Net{Dial: dial}, servers)
	slices.Sort(addrs)
	wantAddrs := []string{"[::1]:9", "h.example:443", "h.example:80", "h.example:8443", "same.example:443", "same.example:443", "ws.example:80", "wss.example:443"}
	slices.Sort(wantAddrs)
	if !slices.Equal(addrs, wantAddrs) {
		t.Fatalf("dialled addresses = %v, want %v", addrs, wantAddrs)
	}
	if len(got) != 9 {
		t.Fatalf("findings = %d, want 9: %+v", len(got), got)
	}
	if got[1].Server != "https" || got[6].Server != "duplicate" {
		t.Errorf("deduplicated target findings lost server order: %+v", got)
	}
}

func TestEpClassify(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code string
	}{
		{"dns", &net.DNSError{IsNotFound: true}, "MCP_NET_001"},
		{"dns timeout", &net.DNSError{IsTimeout: true}, "MCP_NET_003"},
		{"deadline", context.DeadlineExceeded, "MCP_NET_003"},
		{"refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, "MCP_NET_002"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fd := Endpoints(context.Background(), Env{}, Net{Timeout: 37 * time.Millisecond,
				Dial: func(context.Context, string, string) (net.Conn, error) { return nil, tc.err }},
				[]clients.Server{epServer("remote", "http", "http://h.example")})
			if len(fd) != 1 || fd[0].Code != tc.code {
				t.Fatalf("Endpoints() = %+v, want %s", fd, tc.code)
			}
			if tc.code == "MCP_NET_003" && !strings.Contains(fd[0].Message, "37ms") {
				t.Errorf("timeout message = %q, want effective timeout", fd[0].Message)
			}
		})
	}
}

func TestEpTimeoutBound(t *testing.T) {
	servers := make([]clients.Server, 20)
	for i := range servers {
		servers[i] = epServer(string(rune('a'+i)), "http", "http://host"+string(rune('a'+i))+".example")
	}
	var active, maximum atomic.Int32
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for {
			old := maximum.Load()
			if n <= old || maximum.CompareAndSwap(old, n) {
				break
			}
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	start := time.Now()
	got := Endpoints(context.Background(), Env{}, Net{Dial: dial, Timeout: 50 * time.Millisecond}, servers)
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("Endpoints took %s, want <2s", elapsed)
	}
	if maximum.Load() > 8 {
		t.Errorf("maximum concurrent dials = %d, want <=8", maximum.Load())
	}
	if len(got) != len(servers) {
		t.Fatalf("findings = %d, want %d", len(got), len(servers))
	}
	for _, fd := range got {
		if fd.Code != "MCP_NET_003" {
			t.Errorf("finding = %+v, want timeout", fd)
		}
	}
}

func TestEpProxyNote(t *testing.T) {
	dial := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused")
	}
	server := []clients.Server{epServer("remote", "http", "http://h.example")}
	for _, tc := range []struct {
		name string
		env  Env
		want bool
	}{
		{"set", Env{LookupEnv: func(k string) (string, bool) { return "proxy", k == "https_proxy" }}, true},
		{"unset", Env{LookupEnv: func(string) (string, bool) { return "", false }}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Endpoints(context.Background(), tc.env, Net{Dial: dial}, server)
			if strings.Contains(got[0].Message, "proxy settings are not used") != tc.want {
				t.Errorf("message = %q, proxy note want %v", got[0].Message, tc.want)
			}
		})
	}
}

func TestEpNoValues(t *testing.T) {
	server := epServer("secret", "http", "https://u:CANARY-USR@h.example/CANARY-PATH?k=CANARY-Q")
	got := Endpoints(context.Background(), Env{}, Net{Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused")
	}}, []clients.Server{server})
	if len(got) != 1 {
		t.Fatalf("findings = %+v, want one", got)
	}
	if !strings.Contains(got[0].Message, "https://h.example/…") || strings.Contains(got[0].Message, "CANARY") {
		t.Errorf("message exposes or omits redacted URL: %q", got[0].Message)
	}
	if err := got[0].Validate(); err != nil {
		t.Errorf("finding validation: %v", err)
	}
	if got[0].Resolution == "" || got[0].Fixable {
		t.Errorf("finding resolution/fixable = %+v", got[0])
	}
}
