package app

import (
	"context"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
	pb "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestTerminalHTTPFailureVisibleInGRPCReadiness(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.HTTP.Listen = "127.0.0.1:0"
	cfg.GRPC.Listen = "127.0.0.1:0"
	cfg.TCP.Enabled = false
	cfg.Upstream.Enabled = false
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		shutdown, done := context.WithTimeout(context.Background(), time.Second*3)
		defer done()
		_ = a.Shutdown(shutdown)
	}()
	_ = a.httpLn.Close()
	until := time.Now().Add(time.Second * 3)
	for a.processor.Stats().TerminalError == "" && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	conn, err := grpc.NewClient(a.Addresses().GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	health, err := pb.NewGatewayClient(conn).GetHealth(context.Background(), &pb.GetHealthRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if health.GetReady() || health.GetStatus() != "server_failure" {
		t.Fatalf("health %+v", health)
	}
}
