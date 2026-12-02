package grpcapi

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cec406/Projects/cot-edge-gateway/internal/forwarder"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	pb "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

func TestClosedStoreUnready(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "journal"), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	srv := New(s, forwarder.New(s, "", false, 0, 0, 0), &gateway.Processor{Store: s})
	health, err := srv.GetHealth(context.Background(), &pb.GetHealthRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if health.GetReady() || health.GetStatus() != "storage_failure" || health.GetQueue().GetDurable() {
		t.Fatalf("health %+v", health)
	}
}
