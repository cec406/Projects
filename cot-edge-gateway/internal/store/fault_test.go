package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
)

type faultyFile struct {
	journalFile
	failWrite, failSync bool
}

func (f *faultyFile) Write(b []byte) (int, error) {
	if f.failWrite {
		n, _ := f.journalFile.Write(b[:len(b)/2])
		return n, io.ErrUnexpectedEOF
	}
	return f.journalFile.Write(b)
}
func (f *faultyFile) Sync() error {
	if f.failSync {
		return errors.New("injected sync failure")
	}
	return f.journalFile.Sync()
}
func TestJournalFaultsPoisonUntilReopen(t *testing.T) {
	for _, mode := range []string{"write", "sync"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal")
			s, err := Open(path, 5, 5)
			if err != nil {
				t.Fatal(err)
			}
			s.file = &faultyFile{journalFile: s.file, failWrite: mode == "write", failSync: mode == "sync"}
			ev := cot.SyntheticEvent("SYNTH-A", 1, 2, 3, time.Now())
			if _, err = s.Enqueue(ev); !errors.Is(err, ErrUnhealthy) {
				t.Fatalf("first: %v", err)
			}
			if s.Stats().Durable || s.Stats().StorageError == "" {
				t.Fatal("failure not observable")
			}
			before, _ := os.ReadFile(path)
			if _, err = s.Enqueue(ev); !errors.Is(err, ErrUnhealthy) {
				t.Fatalf("second: %v", err)
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("wrote after poisoning")
			}
			_ = s.Close()
			recovered, err := Open(path, 5, 5)
			if mode == "write" {
				if err == nil {
					recovered.Close()
					t.Fatal("partial record should require repair")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			if recovered.Stats().Pending != 1 {
				t.Fatal("synced record not replayed")
			}
		})
	}
}

func TestAckSyncFailurePoisons(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	s, err := Open(path, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Enqueue(cot.SyntheticEvent("SYNTH-A", 1, 2, 3, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	s.file = &faultyFile{journalFile: s.file, failSync: true}
	if err := s.Ack(r.Event.ID); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("ack: %v", err)
	}
	if _, err := s.Peek(); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("peek after error: %v", err)
	}
	if err := s.Ack(r.Event.ID); !errors.Is(err, ErrUnhealthy) {
		t.Fatalf("retry ack: %v", err)
	}
	_ = s.Close()
	reopened, err := Open(path, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	// A full ack record may have reached disk despite a failed fsync: its
	// outcome was ambiguous, and replay determines the observed state.
	if got := reopened.Stats().Pending; got != 0 {
		t.Fatalf("replay pending=%d", got)
	}
}

func TestCompactionFaultsPoison(t *testing.T) {
	for _, mode := range []string{"dirsync", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal")
			s, err := Open(path, 5, 5)
			if err != nil {
				t.Fatal(err)
			}
			first, err := s.Enqueue(cot.SyntheticEvent("SYNTH-A", 1, 2, 3, time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			s.writes = 128
			if mode == "dirsync" {
				s.syncDir = func(string) error { return errors.New("injected dir sync failure") }
			} else {
				s.reopen = func(string) (journalFile, error) { return nil, errors.New("injected reopen failure") }
			}
			if err = s.Ack(first.Event.ID); !errors.Is(err, ErrUnhealthy) {
				t.Fatalf("ack: %v", err)
			}
			before, _ := os.ReadFile(path)
			if err = s.Ack(first.Event.ID); !errors.Is(err, ErrUnhealthy) {
				t.Fatalf("second: %v", err)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Fatal("wrote after failed compaction")
			}
			if s.file != nil {
				t.Fatal("old unlinked handle remains open")
			}
			_ = s.Close()
			reopened, err := Open(path, 5, 5)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if reopened.Stats().Pending != 1 {
				t.Fatal("pending event lost")
			}
		})
	}
}

func TestRestartCompactionAndReducedCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	s, err := Open(path, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		r, e := s.Enqueue(cot.SyntheticEvent(fmt.Sprintf("SYNTH-%d", i), 1, 2, 3, time.Now()))
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, r.Event.ID)
	}
	for _, id := range ids {
		if e := s.Ack(id); e != nil {
			t.Fatal(e)
		}
	}
	_ = s.Close()
	// Original journal held three simultaneous pending events before later acks.
	s, err = Open(path, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s.Stats().Pending != 0 || s.Stats().Recent != 1 {
		t.Fatalf("stats %+v", s.Stats())
	}
	_ = s.Close()
	for i := 0; i < 5; i++ {
		s, err = Open(path, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 2048 {
		t.Fatalf("unexpected journal growth: %d", len(data))
	}
}
