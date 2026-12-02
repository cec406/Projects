package store

import (
	"fmt"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentAccess(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "journal"), 128, 128)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for n := 0; n < 40; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			event := cot.SyntheticEvent(fmt.Sprintf("SYNTH-%d", n), 1, 2, 3, time.Now())
			r, err := s.Enqueue(event)
			if err != nil {
				t.Error(err)
				return
			}
			_ = s.List(ListOptions{})
			_ = s.Stats()
			if err := s.Ack(r.Event.ID); err != nil {
				t.Error(err)
			}
		}(n)
	}
	wg.Wait()
	if s.Stats().Pending != 0 {
		t.Fatal("pending events remain")
	}
}
