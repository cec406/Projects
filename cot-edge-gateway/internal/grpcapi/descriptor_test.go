package grpcapi

import (
	"testing"

	cotedgev1 "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestGeneratedDescriptorGoPackage(t *testing.T) {
	opts, ok := cotedgev1.File_cotedge_v1_gateway_proto.Options().(*descriptorpb.FileOptions)
	if !ok {
		t.Fatal("descriptor has no file options")
	}
	const want = "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1;cotedgev1"
	if got := opts.GetGoPackage(); got != want {
		t.Fatalf("generated descriptor go_package = %q, want %q", got, want)
	}
}
