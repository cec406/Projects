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

func TestValidation(t *testing.T) {
	valid := `{"checks":[{"id":"a","name":"A","required":true,"type":"http","url":"http://127.0.0.1:80/","timeout":"1s"}]}`
	if _, e := Parse(strings.NewReader(valid)); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{`{"checks":[]}`, strings.Replace(valid, `"required":true,`, "", 1), strings.Replace(valid, "127.0.0.1:80/", "user:pass@127.0.0.1/", 1), strings.Replace(valid, "127.0.0.1:80/", "127.0.0.1/?token=x", 1), strings.Replace(valid, "127.0.0.1:80/", "127.0.0.1/#x", 1), strings.Replace(valid, "127.0.0.1:80/", "0.0.0.0/", 1), strings.Replace(valid, "127.0.0.1:80/", "*.example.com/", 1), strings.Replace(valid, `"timeout":"1s"`, `"timeout":"1h"`, 1), strings.Replace(valid, `"timeout":"1s"`, `"timeout":"1s","extra":1`, 1), valid + ` {}`} {
		if _, e := Parse(strings.NewReader(s)); e == nil {
			t.Errorf("accepted %s", s)
		}
	}
	c := Check{ID: "a", Name: "x", Type: "cert", Host: "127.0.0.1", Port: 443, Timeout: "1s", MinDays: -1}
	if Validate(Plan{[]Check{c}}) == nil {
		t.Error("negative threshold accepted")
	}
	c.MinDays = 3
	if Validate(Plan{[]Check{c, c}}) == nil {
		t.Error("duplicate accepted")
	}
}

type fakeDNS struct{}

func (fakeDNS) LookupHost(ctx context.Context, h string) ([]string, error) {
	if h == "ok.example" {
		return []string{"192.0.2.1"}, nil
	}
	return nil, fmt.Errorf("failure")
}
func TestNetwork(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", 302) })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	s := httptest.NewServer(mux)
	defer s.Close()
	h, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	pn, _ := strconv.Atoi(port)
	n := Network{Resolver: fakeDNS{}}
	cases := []struct {
		c  Check
		ok bool
	}{{Check{Type: "dns", Host: "ok.example"}, true}, {Check{Type: "dns", Host: "no.example"}, false}, {Check{Type: "tcp", Host: h, Port: pn}, true}, {Check{Type: "http", URL: s.URL + "/ok"}, true}, {Check{Type: "http", URL: s.URL + "/redirect"}, false}, {Check{Type: "http", URL: s.URL + "/slow"}, false}}
	for _, tc := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		ok, _ := n.Probe(ctx, tc.c)
		cancel()
		if ok != tc.ok {
			t.Errorf("%+v got %v", tc.c, ok)
		}
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().(*net.TCPAddr)
	l.Close()
	if ok, _ := n.Probe(context.Background(), Check{Type: "tcp", Host: "127.0.0.1", Port: addr.Port}); ok {
		t.Error("closed port passed")
	}
}
func TestTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer s.Close()
	host, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	cert := s.Certificate()
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	n := Network{TLSConfig: &tls.Config{RootCAs: roots}}
	c := Check{Type: "cert", Host: host, Port: port}
	if ok, d := n.Probe(context.Background(), c); !ok {
		t.Fatal(d)
	}
	c.MinDays = 1
	n.Now = func() time.Time { return cert.NotAfter.Add(-time.Hour) }
	if ok, _ := n.Probe(context.Background(), c); ok {
		t.Error("threshold ignored")
	}
	n.Now = nil
	if ok, _ := (Network{}).Probe(context.Background(), c); ok {
		t.Error("untrusted certificate accepted")
	}
	if ok, _ := n.Probe(context.Background(), Check{Type: "http", URL: s.URL}); !ok {
		t.Error("trusted HTTPS failed")
	}
}

type counting struct{ current, maximum atomic.Int32 }

func (p *counting) Probe(ctx context.Context, c Check) (bool, string) {
	n := p.current.Add(1)
	for {
		old := p.maximum.Load()
		if n <= old || p.maximum.CompareAndSwap(old, n) {
			break
		}
	}
	select {
	case <-time.After(10 * time.Millisecond):
	case <-ctx.Done():
	}
	p.current.Add(-1)
	return c.ID != "id1", "synthetic"
}

type lateSuccess struct{}

func (lateSuccess) Probe(ctx context.Context, _ Check) (bool, string) {
	<-ctx.Done()
	return true, "response arrived after cancellation"
}

func TestRunRejectsSuccessAfterDeadline(t *testing.T) {
	p := Plan{Checks: []Check{{ID: "late", Name: "Late result", Required: true, Type: "tcp", Host: "127.0.0.1", Port: 1, Timeout: "10ms"}}}
	r := Run(context.Background(), p, lateSuccess{}, 1, true)
	if r.Outcome != "blocked" || r.Results[0].Status != "fail" || !strings.Contains(r.Results[0].Detail, "timed out") {
		t.Fatalf("late success incorrectly passed: %+v", r)
	}
}

func TestRun(t *testing.T) {
	p := Plan{}
	for i := 0; i < 20; i++ {
		p.Checks = append(p.Checks, Check{ID: fmt.Sprintf("id%d", i), Name: "n", Type: "tcp", Host: "127.0.0.1", Port: 1, Timeout: "1s"})
	}
	worker := &counting{}
	r := Run(context.Background(), p, worker, 3, true)
	if worker.maximum.Load() > 3 || worker.current.Load() != 0 || r.Outcome != "warning" {
		t.Fatalf("%+v active=%d", r, worker.current.Load())
	}
	for i, v := range r.Results {
		if v.ID != p.Checks[i].ID || v.Target != "" {
			t.Fatal("order or redaction")
		}
	}
	p.Checks[1].Required = true
	r = Run(context.Background(), p, worker, 3, false)
	if r.Outcome != "blocked" || r.Results[0].Target == "" {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = Run(ctx, p, worker, 3, true)
	if worker.current.Load() != 0 || r.Outcome != "blocked" {
		t.Fatal(r)
	}
	for k, v := range map[string]int{"pass": 0, "warning": 1, "blocked": 2, "invalid": 3} {
		if ExitCode(k) != v {
			t.Fatal(k)
		}
	}
}
