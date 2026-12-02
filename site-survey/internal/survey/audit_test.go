package survey

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDuplicateKeysAtAllLevels(t *testing.T) {
	cases := []string{
		`{"checks":[],"Checks":[]}`,
		`{"checks":[{"id":"one","ID":"two"}]}`,
		`{"checks":[{"required":true,"REQUIRED":false}]}`,
		`{"checks":[{"required":true,"requ\u0069red":false}]}`,
		`{"checks":[{"host":"127.0.0.1","Host":"192.0.2.1"}]}`,
		`{"checks":[{"other":{"hidden":1,"HIDDEN":2}}]}`,
		`{"checks":[{"other":{"ſ":1,"s":2}}]}`,
	}
	for _, text := range cases {
		_, err := Parse(strings.NewReader(text))
		if err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("expected duplicate key error for %s: %v", text, err)
		}
	}
	// Separate objects in an array may legitimately use the same keys.
	valid := `{"checks":[{"id":"a","name":"one","required":true,"type":"dns","host":"one.example","timeout":"1s"},{"id":"b","name":"two","required":false,"type":"dns","host":"two.example","timeout":"1s"}]}`
	if _, err := Parse(strings.NewReader(valid)); err != nil {
		t.Fatal(err)
	}
}

func TestRedirectNeverReached(t *testing.T) {
	var visits atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { visits.Add(1) }))
	defer dest.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, 302) }))
	defer source.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if ok, _ := (Network{}).Probe(ctx, Check{Type: "http", URL: source.URL}); ok {
		t.Fatal("redirect passed")
	}
	if visits.Load() != 0 {
		t.Fatal("redirect destination was contacted")
	}
}

func TestAmbientProxiesBypassed(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyHits.Add(1); w.WriteHeader(502) }))
	defer proxy.Close()
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		t.Setenv(key, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%t", secure), func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
			var s *httptest.Server
			if secure {
				s = httptest.NewTLSServer(handler)
			} else {
				s = httptest.NewServer(handler)
			}
			defer s.Close()
			_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
			expected := net.JoinHostPort("example.com", port)
			var destCalls atomic.Int32
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				if address == expected {
					destCalls.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, s.Listener.Addr().String())
				}
				if address == proxy.Listener.Addr().String() {
					return (&net.Dialer{}).DialContext(ctx, network, address)
				}
				return nil, fmt.Errorf("unexpected address")
			}
			n := Network{DialContext: dial}
			scheme := "http"
			if secure {
				scheme = "https"
				roots := x509.NewCertPool()
				roots.AddCert(s.Certificate())
				n.TLSConfig = &tls.Config{RootCAs: roots}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if ok, detail := n.Probe(ctx, Check{Type: "http", URL: scheme + "://" + expected + "/"}); !ok {
				t.Fatal(detail)
			}
			if destCalls.Load() != 1 || proxyHits.Load() != 0 {
				t.Fatalf("target dials %d proxy requests %d", destCalls.Load(), proxyHits.Load())
			}
		})
	}
}

// Simulate the transport's detached dial with a context-aware dialer that takes
// time to unwind. A returned check must not leave that call behind a worker.
func TestHTTPDialCancellationAndBound(t *testing.T) {
	var active, maxActive, started atomic.Int32
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("detached dial lost check deadline")
		}
		n := active.Add(1)
		started.Add(1)
		for {
			old := maxActive.Load()
			if n <= old || maxActive.CompareAndSwap(old, n) {
				break
			}
		}
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
		return nil, ctx.Err()
	}
	n := Network{DialContext: dial}
	p := Plan{}
	for i := 0; i < 8; i++ {
		p.Checks = append(p.Checks, Check{ID: strconv.Itoa(i), Name: "test", Required: true, Type: "http", URL: "http://example.com/", Timeout: "40ms"})
	}
	r := Run(context.Background(), p, n, 2, true)
	if r.Outcome != "blocked" || started.Load() != 8 || active.Load() != 0 || maxActive.Load() > 2 {
		t.Fatalf("outcome=%s starts=%d active=%d peak=%d", r.Outcome, started.Load(), active.Load(), maxActive.Load())
	}
}

func TestHTTPSTLSHandshakeHonorsCheckDeadline(t *testing.T) {
	peers := make(chan net.Conn, 1)
	n := Network{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		peers <- server
		return client, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	done := make(chan bool, 1)
	go func() { ok, _ := n.Probe(ctx, Check{Type: "http", URL: "https://example.com/"}); done <- ok }()
	var peer net.Conn
	select {
	case peer = <-peers:
		defer peer.Close()
	case <-time.After(time.Second):
		t.Fatal("TLS dial did not start")
	}
	select {
	case ok := <-done:
		if ok {
			t.Fatal("stalled TLS handshake passed")
		}
	case <-time.After(time.Second):
		peer.Close()
		t.Fatal("stalled TLS handshake was not cancelled")
	}
}

func TestHTTPInFlightCancellation(t *testing.T) {
	entered := make(chan struct{})
	var active atomic.Int32
	n := Network{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		active.Add(1)
		defer active.Add(-1)
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Report, 1)
	p := Plan{Checks: []Check{{ID: "x", Name: "x", Required: true, Type: "http", URL: "http://example.com/", Timeout: "10s"}}}
	go func() { done <- Run(ctx, p, n, 1, true) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("dial did not start")
	}
	cancel()
	select {
	case r := <-done:
		if r.Outcome != "blocked" || active.Load() != 0 {
			t.Fatal("cancellation did not drain dial", r)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not finish")
	}
}
