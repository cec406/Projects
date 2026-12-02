package gateway

import (
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
	"path/filepath"
	"testing"
)

func TestStorageErrorsCounted(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "journal"), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	p := &Processor{Parser: cot.Parser{}, Store: s}
	xml := `<event uid="SYNTH" type="a-f-G" time="2026-01-01T00:00:00Z" start="2026-01-01T00:00:00Z" stale="2026-01-01T00:01:00Z"><point lat="1" lon="2" hae="3"/></event>`
	if _, err = p.Handle([]byte(xml), "tcp", "test"); err == nil {
		t.Fatal("expected error")
	}
	if p.Stats().StorageErrorsTotal != 1 {
		t.Fatalf("stats %+v", p.Stats())
	}
}
