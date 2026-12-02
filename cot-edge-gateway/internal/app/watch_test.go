package app

import (
	"context"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	pb "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestWatchEvictedIdentityCanReappear(t *testing.T) {
	c := config.Default()
	c.DataDir = t.TempDir()
	c.HTTP.Listen = "127.0.0.1:0"
	c.GRPC.Listen = "127.0.0.1:0"
	c.TCP.Enabled = false
	c.Upstream.Enabled = false
	c.QueueCapacity = 1
	c.RecentCapacity = 1
	a, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := a.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	first := cot.SyntheticEvent("SYNTH-A", 1, 2, 3, time.Now())
	r, err := a.Store().Enqueue(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store().Ack(r.Event.ID); err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(a.Addresses().GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	watchCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	stream, err := pb.NewGatewayClient(conn).WatchEvents(watchCtx, &pb.WatchEventsRequest{IncludeRecent: true})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := stream.Recv()
	if err != nil || snapshot.GetId() != r.Event.ID {
		t.Fatalf("snapshot %v %v", snapshot, err)
	}
	other, err := a.Store().Enqueue(cot.SyntheticEvent("SYNTH-B", 1, 2, 3, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store().Ack(other.Event.ID); err != nil {
		t.Fatal(err)
	}
	again, err := a.Store().Enqueue(first)
	if err != nil {
		t.Fatal(err)
	}
	if again.Duplicate {
		t.Fatal("first event was not evicted")
	}
	live1, err := stream.Recv()
	if err != nil || live1.GetId() != other.Event.ID {
		t.Fatalf("other %v %v", live1, err)
	}
	live2, err := stream.Recv()
	if err != nil || live2.GetId() != r.Event.ID {
		t.Fatalf("reappearing identity %v %v", live2, err)
	}
}
