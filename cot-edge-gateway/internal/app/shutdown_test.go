package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
)

func TestShutdownHonorsDeadline(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.HTTP.Listen = "127.0.0.1:0"
	cfg.GRPC.Enabled = false
	cfg.TCP.Enabled = false
	cfg.Upstream.Enabled = false
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	a.httpServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release })
	if err = a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	go func() {
		resp, err := http.Get("http://" + a.Addresses().HTTP)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second * 3):
		t.Fatal("request did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = a.Shutdown(ctx)
	elapsed := time.Since(start)
	close(release)
	if err == nil || elapsed > time.Second {
		t.Fatalf("err=%v elapsed=%s", err, elapsed)
	}
	done, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	_ = a.Shutdown(done)
}
