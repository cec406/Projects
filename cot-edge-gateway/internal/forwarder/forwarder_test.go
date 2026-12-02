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

func TestOutageRecovery(t *testing.T) {
	var available atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !available.Load() {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(202)
	}))
	defer srv.Close()
	s, err := store.Open(filepath.Join(t.TempDir(), "journal"), 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Enqueue(cot.SyntheticEvent("SYNTH", 1, 2, 3, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	f := New(s, srv.URL, true, time.Second, 10*time.Millisecond, 40*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Run(ctx) }()
	defer func() { cancel(); <-done }()
	until := time.Now().Add(3 * time.Second)
	for f.Stats().FailuresTotal == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if f.Stats().FailuresTotal == 0 {
		t.Fatal("no failed attempt")
	}
	if s.Stats().Pending != 1 {
		t.Fatal("lost pending event")
	}
	available.Store(true)
	f.Drain()
	for s.Stats().Pending != 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if s.Stats().Pending != 0 {
		t.Fatal("event not delivered")
	}
}
