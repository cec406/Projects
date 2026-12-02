package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
	pb "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestLoopback(t *testing.T) {
	c := config.Default()
	c.DataDir = t.TempDir()
	c.HTTP.Listen = "127.0.0.1:0"
	c.GRPC.Listen = "127.0.0.1:0"
	c.TCP.Listen = "127.0.0.1:0"
	c.UDP.Enabled = true
	c.UDP.Listen = "127.0.0.1:0"
	c.Upstream.Enabled = false
	a, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		shutdown, c := context.WithTimeout(context.Background(), time.Second*5)
		defer c()
		if err := a.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	now := time.Now().UTC().Format(time.RFC3339)
	stale := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	event := fmt.Sprintf(`<event uid="SYNTH-1" type="a-f-G" time="%s" start="%s" stale="%s"><point lat="1" lon="2" hae="3"/></event>`, now, now, stale)
	conn, err := net.Dial("tcp", a.Addresses().TCP)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte(event[:20]))
	_, _ = conn.Write([]byte(event[20:] + event))
	_ = conn.Close()
	udp, err := net.Dial("udp", a.Addresses().UDP)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = udp.Write([]byte(event))
	_ = udp.Close()
	deadline := time.Now().Add(3 * time.Second)
	for a.Store().Stats().DuplicateTotal < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond * 10)
	}
	if s := a.Store().Stats(); s.AcceptedTotal != 1 || s.DuplicateTotal != 2 {
		t.Fatalf("stats %+v", s)
	}
	resp, err := http.Get("http://" + a.Addresses().HTTP + "/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("http %s", b)
	}
	g, err := grpc.NewClient(a.Addresses().GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	client := pb.NewGatewayClient(g)
	r, err := client.ListEvents(context.Background(), &pb.ListEventsRequest{})
	if err != nil || len(r.GetEvents()) != 1 {
		t.Fatalf("grpc %+v %v", r, err)
	}
}
