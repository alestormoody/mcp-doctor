package checks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alestormoody/mcp-doctor/internal/clients"
	"github.com/alestormoody/mcp-doctor/internal/diag"
)

// EndpointTimeout bounds each endpoint check, including DNS, connect and TLS handshake.
const EndpointTimeout = 5 * time.Second

// Net supplies the only network access used by this package.
type Net struct {
	Dial      func(ctx context.Context, network, addr string) (net.Conn, error)
	Handshake func(ctx context.Context, conn net.Conn, host string, roots *x509.CertPool) error
	RootCAs   *x509.CertPool
	Timeout   time.Duration
}

type endpointTarget struct {
	mode string
	host string
	port string
}

type endpointUse struct {
	server clients.Server
	label  string
	target int
}

type endpointResult struct {
	err       error
	handshake bool
}

// Endpoints checks the remote servers' endpoints without sending an application request.
func Endpoints(ctx context.Context, env Env, nw Net, servers []clients.Server) []diag.Finding {
	targets, uses := endpointTargets(servers)
	if len(uses) == 0 {
		return nil
	}
	if len(targets) > 0 && nw.Dial == nil {
		panic("checks.Endpoints: nil Net.Dial")
	}
	timeout := nw.Timeout
	if timeout == 0 {
		timeout = EndpointTimeout
	}

	results := make([]endpointResult, len(targets))
	sem := make(chan struct{}, 8)
	tlsSem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = checkEndpoint(ctx, nw, timeout, tlsSem, targets[i])
		}(i)
	}
	wg.Wait()

	note := ""
	if proxyIsSet(env) {
		note = " (direct connection tried; proxy settings are not used)"
	}
	findings := make([]diag.Finding, 0, len(uses))
	for _, use := range uses {
		if use.target < 0 {
			message := "Endpoint " + use.label + " has a port outside 1-65535"
			findings = append(findings, checkFinding("MCP_NET_005", use.server, message, ""))
			continue
		}
		result := results[use.target]
		if result.err == nil {
			continue
		}
		code, message := endpointError(result, use.label, timeout)
		findings = append(findings, checkFinding(code, use.server, message+note, ""))
	}
	return findings
}

func endpointTargets(servers []clients.Server) ([]endpointTarget, []endpointUse) {
	var targets []endpointTarget
	var uses []endpointUse
	seen := map[endpointTarget]int{}
	for _, server := range servers {
		if server.Disabled || server.Shadowed || hasRef(server, "url") ||
			server.Transport != "http" && server.Transport != "sse" && server.Transport != "ws" {
			continue
		}
		rawURL := server.URL.Reveal()
		if rawURL == "" {
			continue
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			if supportedEndpointScheme(rawURL) && strings.Contains(err.Error(), "invalid port") {
				uses = append(uses, endpointUse{server: server, label: clients.RedactURL(rawURL), target: -1})
			}
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		mode, port := "tcp", u.Port()
		switch scheme {
		case "http", "ws":
			if port == "" {
				port = "80"
			}
		case "https", "wss":
			mode = "tls"
			if port == "" {
				port = "443"
			}
		default:
			continue
		}
		host := normalizeEndpointHost(u.Hostname())
		if host == "" {
			continue
		}
		label := clients.RedactURL(rawURL)
		if !validEndpointPort(port) {
			uses = append(uses, endpointUse{server: server, label: label, target: -1})
			continue
		}
		target := endpointTarget{mode: mode, host: host, port: port}
		index, ok := seen[target]
		if !ok {
			index = len(targets)
			seen[target] = index
			targets = append(targets, target)
		}
		uses = append(uses, endpointUse{server: server, label: label, target: index})
	}
	return targets, uses
}

func supportedEndpointScheme(rawURL string) bool {
	scheme, _, ok := strings.Cut(rawURL, "://")
	if !ok {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "ws", "wss":
		return true
	default:
		return false
	}
}

func normalizeEndpointHost(host string) string {
	if i := strings.LastIndex(host, "%"); i >= 0 && strings.Contains(host[:i], ":") {
		return strings.ToLower(host[:i]) + host[i:]
	}
	return strings.ToLower(host)
}

func tlsEndpointHost(host string) string {
	if i := strings.LastIndex(host, "%"); i >= 0 && strings.Contains(host[:i], ":") {
		return host[:i]
	}
	return host
}

func validEndpointPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func checkEndpoint(parent context.Context, nw Net, timeout time.Duration, tlsSem chan struct{}, target endpointTarget) endpointResult {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	conn, err := nw.Dial(ctx, "tcp", net.JoinHostPort(target.host, target.port))
	if err != nil {
		return endpointResult{err: err}
	}
	if target.mode == "tcp" {
		_ = conn.Close()
		return endpointResult{}
	}

	handshakeFn := nw.Handshake
	if handshakeFn == nil {
		handshakeFn = tlsHandshake
	}
	select {
	case tlsSem <- struct{}{}:
	case <-ctx.Done():
		_ = conn.Close()
		return endpointResult{err: ctx.Err(), handshake: true}
	}
	handshake := make(chan error, 1)
	go func() {
		defer func() { <-tlsSem }()
		handshake <- handshakeFn(ctx, conn, tlsEndpointHost(target.host), nw.RootCAs)
	}()
	select {
	case err = <-handshake:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return endpointResult{err: err, handshake: true}
	}
	_ = conn.Close()
	return endpointResult{handshake: true}
}

func tlsHandshake(ctx context.Context, conn net.Conn, host string, roots *x509.CertPool) error {
	return tls.Client(conn, &tls.Config{
		ServerName: host,
		RootCAs:    roots,
		MinVersion: tls.VersionTLS12,
	}).HandshakeContext(ctx)
}

func endpointError(result endpointResult, label string, timeout time.Duration) (string, string) {
	var netErr net.Error
	if errors.Is(result.err, context.DeadlineExceeded) || errors.As(result.err, &netErr) && netErr.Timeout() {
		return "MCP_NET_003", "Endpoint " + label + " did not answer within " + timeout.String()
	}
	if result.handshake {
		message := "TLS handshake with " + label + " failed"
		var certErr *tls.CertificateVerificationError
		var hostnameErr x509.HostnameError
		if errors.As(result.err, &certErr) || errors.As(result.err, &hostnameErr) {
			message += ": certificate not trusted for this host"
		}
		return "MCP_NET_004", message
	}
	var dnsErr *net.DNSError
	if errors.As(result.err, &dnsErr) {
		return "MCP_NET_001", "Host of endpoint " + label + " cannot be resolved"
	}
	return "MCP_NET_002", "Endpoint " + label + " refuses the connection or is unreachable"
}

func proxyIsSet(env Env) bool {
	if env.LookupEnv == nil {
		return false
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if _, ok := env.LookupEnv(key); ok {
			return true
		}
	}
	return false
}
