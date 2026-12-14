package checks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http/httptest"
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

func TestEpTLSVerificationIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var handshakes atomic.Int32
	servers := make([]clients.Server, 20)
	for i := range servers {
		servers[i] = epServer(string(rune('a'+i)), "http", "https://host"+string(rune('a'+i))+".example")
	}
	start := time.Now()
	got := Endpoints(context.Background(), Env{}, Net{
		Timeout: 40 * time.Millisecond,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			client, peer := net.Pipe()
			go func() {
				<-ctx.Done()
				_ = peer.Close()
			}()
			return client, nil
		},
		Handshake: func(context.Context, net.Conn, string, *x509.CertPool) error {
			handshakes.Add(1)
			<-release // simulates a platform verifier that ignores context cancellation
			return nil
		},
	}, servers)
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("Endpoints took %s, want a bounded TLS verification", elapsed)
	}
	if handshakes.Load() > 8 {
		t.Errorf("platform verifications = %d, want at most 8", handshakes.Load())
	}
	if len(got) != len(servers) {
		t.Fatalf("Endpoints() returned %d findings, want %d", len(got), len(servers))
	}
	for _, fd := range got {
		if fd.Code != "MCP_NET_003" {
			t.Fatalf("Endpoints() = %+v, want only MCP_NET_003", got)
		}
	}
}

func TestEpInvalidPortSkipped(t *testing.T) {
	for _, rawURL := range []string{"http://h.example:0", "https://h.example:65536", "https://h.example:abc", "https://h.example:-1"} {
		t.Run(rawURL, func(t *testing.T) {
			targets, uses := endpointTargets([]clients.Server{epServer("bad-port", "http", rawURL)})
			if len(targets) != 0 || len(uses) != 1 || uses[0].target != -1 {
				t.Fatalf("endpointTargets(%q) = %v, %v; want invalid use", rawURL, targets, uses)
			}
			got := Endpoints(context.Background(), Env{}, Net{}, []clients.Server{epServer("bad-port", "http", rawURL)})
			if len(got) != 1 || got[0].Code != "MCP_NET_005" {
				t.Fatalf("Endpoints(%q) = %+v, want MCP_NET_005", rawURL, got)
			}
		})
	}
}

func TestEpScopedIPv6Host(t *testing.T) {
	if got := normalizeEndpointHost("FE80::1%LAN0"); got != "fe80::1%LAN0" {
		t.Errorf("normalizeEndpointHost = %q", got)
	}
	if got := tlsEndpointHost("fe80::1%LAN0"); got != "fe80::1" {
		t.Errorf("tlsEndpointHost = %q", got)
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

type epReadResult struct {
	bytes int64
	err   error
}

func epListen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func epWaitRead(t *testing.T, reads <-chan epReadResult) epReadResult {
	t.Helper()
	select {
	case got := <-reads:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("server did not finish reading the endpoint connection")
		return epReadResult{}
	}
}

func TestEpLoopbackTCP(t *testing.T) {
	listener := epListen(t)
	reads := make(chan epReadResult, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			reads <- epReadResult{err: err}
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := io.Copy(io.Discard, conn)
		reads <- epReadResult{bytes: n, err: err}
	}()

	got := Endpoints(context.Background(), Env{}, Net{Dial: (&net.Dialer{}).DialContext},
		[]clients.Server{epServer("tcp", "http", "http://"+listener.Addr().String())})
	if len(got) != 0 {
		t.Fatalf("Endpoints() = %+v, want reachable", got)
	}
	read := epWaitRead(t, reads)
	if read.bytes != 0 || read.err != nil {
		t.Errorf("server read = %d bytes, %v; want zero bytes and EOF", read.bytes, read.err)
	}
}

func TestEpLoopbackRefused(t *testing.T) {
	listener := epListen(t)
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	got := Endpoints(context.Background(), Env{}, Net{Dial: (&net.Dialer{}).DialContext, Timeout: 10 * time.Second},
		[]clients.Server{epServer("refused", "http", "http://"+addr)})
	if len(got) != 1 || got[0].Code != "MCP_NET_002" {
		t.Fatalf("Endpoints() = %+v, want MCP_NET_002", got)
	}
}

func TestEpLoopbackTLS(t *testing.T) {
	certificateServer := httptest.NewTLSServer(nil)
	certificate := certificateServer.TLS.Certificates[0]
	leaf := certificateServer.Certificate()
	certificateServer.Close()

	t.Run("trusted", func(t *testing.T) {
		listener := epListen(t)
		reads := make(chan epReadResult, 1)
		go epServeTLS(listener, certificate, reads)
		roots := x509.NewCertPool()
		roots.AddCert(leaf)
		got := Endpoints(context.Background(), Env{}, Net{Dial: (&net.Dialer{}).DialContext, RootCAs: roots},
			[]clients.Server{epServer("tls", "http", "https://"+listener.Addr().String())})
		if len(got) != 0 {
			t.Fatalf("Endpoints() = %+v, want reachable", got)
		}
		read := epWaitRead(t, reads)
		if read.bytes != 0 || read.err != nil {
			t.Errorf("TLS server read = %d bytes, %v; want zero application bytes and EOF", read.bytes, read.err)
		}
	})

	t.Run("untrusted", func(t *testing.T) {
		listener := epListen(t)
		reads := make(chan epReadResult, 1)
		go epServeTLS(listener, certificate, reads)
		got := Endpoints(context.Background(), Env{}, Net{Dial: (&net.Dialer{}).DialContext},
			[]clients.Server{epServer("tls", "http", "https://"+listener.Addr().String())})
		if len(got) != 1 || got[0].Code != "MCP_NET_004" || !strings.Contains(got[0].Message, "certificate not trusted") {
			t.Fatalf("Endpoints() = %+v, want untrusted MCP_NET_004", got)
		}
		_ = epWaitRead(t, reads)
	})
}

func epServeTLS(listener net.Listener, certificate tls.Certificate, reads chan<- epReadResult) {
	conn, err := listener.Accept()
	if err != nil {
		reads <- epReadResult{err: err}
		return
	}
	defer func() { _ = conn.Close() }()
	tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		reads <- epReadResult{err: err}
		return
	}
	_ = tlsConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := io.Copy(io.Discard, tlsConn)
	reads <- epReadResult{bytes: n, err: err}
}

func TestEpLoopbackTLSOnPlainPort(t *testing.T) {
	listener := epListen(t)
	done := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
		close(done)
	}()
	got := Endpoints(context.Background(), Env{}, Net{Dial: (&net.Dialer{}).DialContext},
		[]clients.Server{epServer("plain", "http", "https://"+listener.Addr().String())})
	if len(got) != 1 || got[0].Code != "MCP_NET_004" {
		t.Fatalf("Endpoints() = %+v, want MCP_NET_004", got)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("plain server did not accept TLS connection")
	}
}

func TestEpNoTargetsAndNilDial(t *testing.T) {
	if EndpointTimeout != 5*time.Second {
		t.Errorf("EndpointTimeout = %s, want 5s", EndpointTimeout)
	}
	if got := Endpoints(context.Background(), Env{}, Net{}, []clients.Server{epServer("local", "stdio", "")}); got != nil {
		t.Errorf("no targets = %+v, want nil", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("eligible endpoint with nil Dial did not panic")
		}
	}()
	_ = Endpoints(context.Background(), Env{}, Net{}, []clients.Server{epServer("remote", "http", "http://h.example")})
}
