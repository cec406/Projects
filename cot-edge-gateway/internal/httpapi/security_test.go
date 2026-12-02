package httpapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/forwarder"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

func TestDrainSecurityAndReadiness(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "journal"), 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := forwarder.New(s, "", false, 0, 0, 0)
	p := &gateway.Processor{Parser: cot.Parser{}, Store: s}
	api, err := New(s, f, p)
	if err != nil {
		t.Fatal(err)
	}
	api.SetAllowedHost("127.0.0.1:8080")
	h := api.Handler()
	cases := []struct {
		host, origin, header string
		want                 int
	}{
		{"127.0.0.1:8080", "http://evil.test", "", 403},
		{"127.0.0.1:8080", "http://evil.test", "drain", 403},
		{"evil.test:8080", "http://evil.test:8080", "drain", 403},
		{"127.0.0.1:8080", "http://127.0.0.1:8080", "drain", 202},
		{"127.0.0.1:8080", "", "drain", 202},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/v1/queue/drain", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.header != "" {
			r.Header.Set("X-Cot-Edge-Request", c.header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%+v: %d", c, w.Code)
		}
	}
	p.TerminalFailure("tcp", http.ErrServerClosed)
	r := httptest.NewRequest("GET", "http://127.0.0.1:8080/readyz", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("terminal failure ready: %d", w.Code)
	}
	_ = s.Close()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("storage failure ready: %d", w.Code)
	}
}
