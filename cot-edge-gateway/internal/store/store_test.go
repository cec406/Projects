package store

import (
	"errors"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistenceDedup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.jsonl")
	s, e := Open(path, 1, 2)
	if e != nil {
		t.Fatal(e)
	}
	ev := cot.SyntheticEvent("SYNTH", 1, 2, 3, time.Now())
	r, e := s.Enqueue(ev)
	if e != nil {
		t.Fatal(e)
	}
	if d, e := s.Enqueue(ev); e != nil || !d.Duplicate {
		t.Fatal(d, e)
	}
	ev.Latitude = 2
	if _, e = s.Enqueue(ev); e == nil {
		t.Fatal("expected conflict")
	}
	ev.UID = "OTHER"
	if _, e = s.Enqueue(ev); !errors.Is(e, ErrQueueFull) {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(path, 1, 2)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.Get(r.Event.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.Ack(r.Event.ID); e != nil {
		t.Fatal(e)
	}
}
