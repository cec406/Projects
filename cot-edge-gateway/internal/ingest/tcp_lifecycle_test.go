package ingest

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

func testProcessor(t *testing.T) *gateway.Processor {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "journal"), 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &gateway.Processor{Parser: cot.Parser{}, Store: s}
}
func TestConcurrentAcceptAndShutdown(t *testing.T) {
	p := testProcessor(t)
	for i := 0; i < 20; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		srv := NewTCP("127.0.0.1:0", 4096, 32, time.Second, time.Second, p)
		if err := srv.Start(ctx); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for j := 0; j < 20; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, e := net.DialTimeout("tcp", srv.Addr(), time.Second)
				if e == nil {
					_, _ = c.Write([]byte("<event"))
					_ = c.Close()
				}
			}()
		}
		cancel()
		done := make(chan struct{})
		go func() { srv.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown stuck")
		}
		wg.Wait()
	}
}
func TestFrameDeadlineAndTruncation(t *testing.T) {
	p := testProcessor(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv := NewTCP("127.0.0.1:0", 4096, 4, time.Second, 80*time.Millisecond, p)
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); srv.Wait() }()
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("<event "))
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	_, err = conn.Read(b[:])
	if err == nil {
		t.Fatal("expected deadline close")
	}
	until := time.Now().Add(time.Second)
	for p.Stats().TruncatedTotal == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if p.Stats().TruncatedTotal == 0 {
		t.Fatal("truncated frame not counted")
	}
}
func TestUnexpectedListenerCloseIsReported(t *testing.T) {
	p := testProcessor(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv := NewTCP("127.0.0.1:0", 4096, 4, time.Second, time.Second, p)
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_ = srv.listener.Close()
	<-srv.Done()
	cancel()
	srv.Wait()
	if p.Stats().TerminalError == "" {
		t.Fatal("terminal listener error not recorded")
	}
}
