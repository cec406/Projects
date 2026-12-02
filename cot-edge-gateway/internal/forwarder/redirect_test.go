package forwarder

import (
	"context"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestRedirectDoesNotAcknowledge(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			gets.Add(1)
			w.WriteHeader(200)
			return
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer srv.Close()
	s, e := store.Open(filepath.Join(t.TempDir(), "journal"), 2, 2)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	_, e = s.Enqueue(cot.SyntheticEvent("SYNTH", 1, 2, 3, time.Now()))
	if e != nil {
		t.Fatal(e)
	}
	f := New(s, srv.URL, true, time.Second, time.Second, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Run(ctx) }()
	until := time.Now().Add(time.Second * 3)
	for f.Stats().FailuresTotal == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if f.Stats().FailuresTotal == 0 || s.Stats().Pending != 1 || gets.Load() != 0 {
		t.Fatalf("stats=%+v queue=%+v GETs=%d", f.Stats(), s.Stats(), gets.Load())
	}
}
