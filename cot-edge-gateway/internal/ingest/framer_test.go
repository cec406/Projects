package ingest

import (
	"strings"
	"testing"
)

func TestFramerFragmentsAndBounds(t *testing.T) {
	event := `<event uid="x"><point lat="1"/></event>`
	f := NewFramer(128)
	for _, part := range []string{event[:4], event[4:17], event[17:] + event} {
		f.Push([]byte(part))
	}
	for i := 0; i < 2; i++ {
		frame, ready, err := f.Next()
		if err != nil || !ready || string(frame) != event {
			t.Fatalf("frame %q ready=%v err=%v", frame, ready, err)
		}
	}
	if _, ready, err := f.Next(); err != nil || ready {
		t.Fatalf("%v %v", ready, err)
	}
	oversized := NewFramer(32)
	oversized.Push([]byte(`<event>` + strings.Repeat("x", 33)))
	if _, _, err := oversized.Next(); err == nil {
		t.Fatal("expected limit error")
	}
	malformed := NewFramer(128)
	malformed.Push([]byte(`<event><point></event>`))
	if _, _, err := malformed.Next(); err == nil {
		t.Fatal("expected malformed error")
	}
}
