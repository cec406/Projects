package survey

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Resolver permits isolated tests; nil uses the host's configured resolver.
type Resolver interface {
	LookupHost(context.Context, string) ([]string, error)
}
type Network struct {
	Resolver  Resolver
	TLSConfig *tls.Config
	Now       func() time.Time
	// DialContext is an optional context-aware HTTP dial adapter, mainly for tests.
	// It must return promptly when its context is cancelled.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

// Probe deliberately returns fixed explanations rather than raw network errors,
// URLs, headers, DNS answers or certificate subjects.
func (n Network) Probe(ctx context.Context, c Check) (bool, string) {
	resolver := n.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	switch c.Type {
	case "dns":
		addresses, err := resolver.LookupHost(ctx, c.Host)
		if err != nil || len(addresses) == 0 {
			return false, reason(ctx, "DNS lookup failed; check the configured resolver and record.")
		}
		return true, "DNS resolved at least one address."
	case "tcp":
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
		if err != nil {
			return false, reason(ctx, "TCP connection failed; check service, route and firewall.")
		}
		conn.Close()
		return true, "TCP connection established."
	case "http":
		// Track dial and TLS handshake work even if Transport detaches its dial
		// context. Cleanup cancels and joins it before the worker takes another job.
		tr, cleanup := n.httpTransport(ctx)
		defer cleanup()
		client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
		if err != nil {
			return false, "Could not construct request; inspect the plan."
		}
		resp, err := client.Do(req)
		if err != nil {
			return false, reason(ctx, "HTTP request failed; check service, TLS trust, route and firewall.")
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return false, fmt.Sprintf("HTTP returned status %d; inspect the service (redirects are not followed).", resp.StatusCode)
		}
		return true, fmt.Sprintf("HTTP returned status %d.", resp.StatusCode)
	case "cert":
		dialer := tls.Dialer{NetDialer: &net.Dialer{}, Config: n.tlsConfig()}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
		if err != nil {
			return false, reason(ctx, "TLS connection or certificate verification failed; check trust, hostname, validity and service.")
		}
		defer conn.Close()
		state := conn.(*tls.Conn).ConnectionState()
		if len(state.PeerCertificates) == 0 {
			return false, "No peer certificate presented; check the TLS service."
		}
		now := time.Now()
		if n.Now != nil {
			now = n.Now()
		}
		if state.PeerCertificates[0].NotAfter.Before(now.Add(time.Duration(c.MinDays) * 24 * time.Hour)) {
			return false, "Verified certificate expires before the minimum remaining lifetime; renew it."
		}
		return true, "Verified certificate meets the minimum remaining lifetime."
	}
	return false, "Unsupported check type."
}

// dialGroup gates late transport dials and joins all started work. Add and Wait
// cannot race: closing the gate under the mutex prevents any later Add.
type dialGroup struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func (g *dialGroup) start() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.wg.Add(1)
	return true
}
func (g *dialGroup) close() { g.mu.Lock(); g.closed = true; g.mu.Unlock() }

func (n Network) httpTransport(ctx context.Context) (*http.Transport, func()) {
	probeCtx, cancelProbe := context.WithCancel(ctx)
	var group dialGroup
	baseDial := n.DialContext
	if baseDial == nil {
		baseDial = (&net.Dialer{}).DialContext
	}
	dial := func(transportCtx context.Context, network, address string, useTLS bool) (net.Conn, error) {
		if !group.start() {
			return nil, context.Canceled
		}
		defer group.wg.Done()
		// Transport can remove the request's deadline from transportCtx. Derive
		// from the original per-check context instead, while respecting both.
		dialCtx, cancel := context.WithCancel(probeCtx)
		stop := context.AfterFunc(transportCtx, cancel)
		defer stop()
		defer cancel()
		if err := dialCtx.Err(); err != nil {
			return nil, err
		}
		conn, err := baseDial(dialCtx, network, address)
		if err != nil {
			if conn != nil {
				conn.Close()
			}
			return nil, err
		}
		if err = dialCtx.Err(); err != nil {
			conn.Close()
			return nil, err
		}
		if !useTLS {
			return conn, nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			conn.Close()
			return nil, err
		}
		cfg := n.tlsConfig()
		cfg.ServerName = host
		// A custom TLS dialer implements HTTP/1.1 only; never negotiate h2.
		cfg.NextProtos = []string{"http/1.1"}
		tlsConn := tls.Client(conn, cfg)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			conn.Close()
			return nil, err
		}
		return tlsConn, nil
	}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dial(ctx, network, address, false)
		},
		DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dial(ctx, network, address, true)
		},
	}
	cleanup := func() { group.close(); cancelProbe(); tr.CloseIdleConnections(); group.wg.Wait() }
	return tr, cleanup
}

func (n Network) tlsConfig() *tls.Config {
	if n.TLSConfig == nil {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	cfg := n.TLSConfig.Clone()
	cfg.InsecureSkipVerify = false
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return cfg
}
func reason(ctx context.Context, fallback string) string {
	if ctx.Err() != nil {
		return "Check timed out or was cancelled; verify reachability and retry."
	}
	return fallback
}
