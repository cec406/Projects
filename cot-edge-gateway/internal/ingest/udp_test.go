package ingest

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestOversizedUDPCounted(t *testing.T) {
	p := testProcessor(t)
	ctx, cancel := context.WithCancel(context.Background())
	srv := NewUDP("127.0.0.1:0", 1024, time.Second, p)
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-srv.Done() }()
	conn, err := net.Dial("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.Write([]byte(strings.Repeat("x", 2048))); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Second)
	for p.Stats().TruncatedTotal == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if p.Stats().TruncatedTotal != 1 {
		t.Fatalf("stats %+v", p.Stats())
	}
}
