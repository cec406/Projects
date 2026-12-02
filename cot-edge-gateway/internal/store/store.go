// Package store implements a bounded, replayable JSONL event journal.
package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/model"
)

var (
	ErrQueueFull = errors.New("event queue is full")
	ErrNotFound  = errors.New("event not found")
	ErrClosed    = errors.New("store is closed")
	ErrUnhealthy = errors.New("journal is unhealthy; reopen required")
)

// ConflictError reports an identical UID/type/time identity with a different
// time envelope or position. The original event remains authoritative locally.
type ConflictError struct {
	ID       string
	Existing model.Event
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("conflicting duplicate for event %s", e.ID)
}

type EnqueueResult struct {
	Event     model.Event
	Duplicate bool
}

type entry struct {
	event model.Event
	seq   uint64
}

type diskRecord struct {
	Seq   uint64       `json:"seq"`
	Op    string       `json:"op"` // event or ack
	ID    string       `json:"id"`
	Event *model.Event `json:"event,omitempty"`
	State string       `json:"state,omitempty"`
}

// Stats are runtime counters except for the queue/recent gauges. Totals reset
// on process restart; replayed records are not counted as newly accepted input.
type Stats struct {
	Pending           int    `json:"pending"`
	PendingCapacity   int    `json:"pending_capacity"`
	Recent            int    `json:"recent"`
	RecentCapacity    int    `json:"recent_capacity"`
	AcceptedTotal     uint64 `json:"accepted_total"`
	DuplicateTotal    uint64 `json:"duplicate_total"`
	ConflictTotal     uint64 `json:"conflict_total"`
	DroppedFullTotal  uint64 `json:"dropped_full_total"`
	AcknowledgedTotal uint64 `json:"acknowledged_total"`
	LastSequence      uint64 `json:"last_sequence"`
	OldestPendingAge  string `json:"oldest_pending_age,omitempty"`
	Durable           bool   `json:"durable"`
	StorageError      string `json:"storage_error,omitempty"`
}

// Store serializes journal writes and protects all in-memory indexes. An
// enqueue is visible only after its JSON line and fsync complete successfully.
type journalFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

type Store struct {
	mu             sync.Mutex
	path           string
	file           journalFile
	storageErr     error
	reopen         func(string) (journalFile, error)
	syncDir        func(string) error
	queueCapacity  int
	recentCapacity int
	entries        map[string]*entry
	order          []string // ascending sequence, at most recentCapacity
	seq            uint64
	writes         uint64
	closed         bool
	notify         chan struct{}
	subscribers    map[uint64]chan model.Event
	nextSubscriber uint64
	accepted       uint64
	duplicates     uint64
	conflicts      uint64
	droppedFull    uint64
	acknowledged   uint64
}

// Open replays path and compacts it when useful. recentCapacity must be at
// least queueCapacity so a restart cannot silently discard pending events.
func Open(path string, queueCapacity, recentCapacity int) (*Store, error) {
	if queueCapacity < 1 || recentCapacity < queueCapacity {
		return nil, fmt.Errorf("recent capacity must be >= queue capacity > 0")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create journal directory: %w", err)
	}
	s := &Store{
		path: path, queueCapacity: queueCapacity, recentCapacity: recentCapacity,
		entries: make(map[string]*entry), notify: make(chan struct{}, 1),
		subscribers: make(map[uint64]chan model.Event),
		reopen:      func(path string) (journalFile, error) { return os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600) },
		syncDir:     syncDirectory,
	}
	if err := s.replay(); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	s.file = file
	// Persist the directory entry for a newly created journal where supported.
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("open journal directory: %w", err)
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		_ = file.Close()
		return nil, fmt.Errorf("sync journal directory: %w", err)
	}
	_ = dir.Close()
	// Compact on every open so repeated short runs cannot grow the journal forever.
	if err := s.compactLocked(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) replay() error {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read journal: %w", err)
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return fmt.Errorf("journal has an incomplete final record; refusing silent truncation")
	}
	pending := 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var record diskRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return fmt.Errorf("journal line %d: %w", line, err)
		}
		if record.Seq == 0 {
			return fmt.Errorf("journal line %d: sequence must be positive", line)
		}
		if record.Seq > s.seq {
			s.seq = record.Seq
		}
		switch record.Op {
		case "event":
			if record.Event == nil || record.ID == "" || record.Event.ID != record.ID {
				return fmt.Errorf("journal line %d: invalid event record", line)
			}
			event := *record.Event
			event.State = record.State
			if event.State != "pending" && event.State != "delivered" {
				return fmt.Errorf("journal line %d: invalid event state", line)
			}
			if err := event.Normalize(); err != nil {
				return fmt.Errorf("journal line %d: %w", line, err)
			}
			if event.ID != record.ID {
				return fmt.Errorf("journal line %d: event identity mismatch", line)
			}
			if _, exists := s.entries[record.ID]; exists {
				return fmt.Errorf("journal line %d: duplicate active event record", line)
			}
			s.entries[record.ID] = &entry{event: event, seq: record.Seq}
			s.order = append(s.order, record.ID)
			if event.State == "pending" {
				pending++
			}
			if len(s.order) > s.recentCapacity {
				remove := -1
				for i, id := range s.order {
					if s.entries[id].event.State == "delivered" {
						remove = i
						break
					}
				}
				if remove >= 0 {
					delete(s.entries, s.order[remove])
					s.order = append(s.order[:remove], s.order[remove+1:]...)
				}
			}
		case "ack":
			e, ok := s.entries[record.ID]
			if !ok {
				return fmt.Errorf("journal line %d: acknowledgement for unknown event", line)
			}
			if e.event.State == "pending" {
				e.event.State = "delivered"
				pending--
			}
			// A reduced capacity may be exceeded transiently during historical
			// replay. Never evict pending events before their later ack records.
			s.trimDeliveredLocked()
		case "checkpoint":
			// Carries the last sequence across compacted snapshots.
		default:
			return fmt.Errorf("journal line %d: unknown operation %q", line, record.Op)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan journal: %w", err)
	}
	if pending > s.queueCapacity {
		return fmt.Errorf("journal contains %d pending events, exceeding configured capacity %d; increase queue_capacity to recover", pending, s.queueCapacity)
	}
	s.trimDeliveredLocked()
	if len(s.order) > s.recentCapacity {
		return fmt.Errorf("recent_capacity %d would evict pending events", s.recentCapacity)
	}
	return nil
}

func (s *Store) trimDeliveredLocked() {
	for len(s.order) > s.recentCapacity {
		remove := -1
		for i, id := range s.order {
			if s.entries[id].event.State == "delivered" {
				remove = i
				break
			}
		}
		if remove < 0 {
			return
		}
		delete(s.entries, s.order[remove])
		s.order = append(s.order[:remove], s.order[remove+1:]...)
	}
}

func (s *Store) poisonLocked(err error) error {
	if s.storageErr == nil {
		s.storageErr = fmt.Errorf("%w: %v", ErrUnhealthy, err)
	}
	return s.storageErr
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Store) appendLocked(record diskRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode journal record: %w", err)
	}
	data = append(data, '\n')
	n, err := s.file.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return s.poisonLocked(fmt.Errorf("append journal: %w", err))
	}
	if err := s.file.Sync(); err != nil {
		return s.poisonLocked(fmt.Errorf("sync journal: %w", err))
	}
	s.writes++
	return nil
}

func (s *Store) maybeCompactLocked() error {
	threshold := uint64(s.recentCapacity * 2)
	if threshold < 128 {
		threshold = 128
	}
	if s.writes >= threshold {
		if err := s.compactLocked(); err != nil {
			return s.poisonLocked(err)
		}
		return nil
	}
	return nil
}

// compactLocked writes a consistent snapshot, fsyncs it, atomically renames
// it, and fsyncs the containing directory. Callers poison the store on failure.
// The old handle is closed immediately after rename, before any fallible step.
func (s *Store) compactLocked() error {
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".journal-*.tmp")
	if err != nil {
		return fmt.Errorf("create compacted journal: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { tmp.Close(); os.Remove(tmpName) }
	writer := bufio.NewWriter(tmp)
	encoder := json.NewEncoder(writer)
	for _, id := range s.order {
		e := s.entries[id]
		record := diskRecord{Seq: e.seq, Op: "event", ID: id, Event: &e.event, State: e.event.State}
		if err := encoder.Encode(record); err != nil {
			cleanup()
			return fmt.Errorf("write compacted journal: %w", err)
		}
	}
	if s.seq > 0 {
		if err := encoder.Encode(diskRecord{Seq: s.seq, Op: "checkpoint"}); err != nil {
			cleanup()
			return fmt.Errorf("write checkpoint: %w", err)
		}
	}
	if err := writer.Flush(); err != nil {
		cleanup()
		return fmt.Errorf("flush compacted journal: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync compacted journal: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close compacted journal: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("replace journal: %w", err)
	}
	oldFile := s.file
	s.file = nil
	if oldFile != nil {
		if err := oldFile.Close(); err != nil {
			return fmt.Errorf("close old journal after rename: %w", err)
		}
	}
	if err := s.syncDir(filepath.Dir(s.path)); err != nil {
		return fmt.Errorf("sync compacted journal directory: %w", err)
	}
	newFile, err := s.reopen(s.path)
	if err != nil {
		return fmt.Errorf("reopen compacted journal: %w", err)
	}
	s.file = newFile
	s.writes = 0
	return nil
}

func (s *Store) Enqueue(event model.Event) (EnqueueResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return EnqueueResult{}, ErrClosed
	}
	if s.storageErr != nil {
		return EnqueueResult{}, s.storageErr
	}
	if event.ReceivedAt.IsZero() {
		event.ReceivedAt = time.Now().UTC()
	}
	// Ingestion can never create an already-delivered event.
	event.State = "pending"
	if err := event.Normalize(); err != nil {
		return EnqueueResult{}, fmt.Errorf("invalid event: %w", err)
	}
	if existing, ok := s.entries[event.ID]; ok {
		if existing.event.EqualPayload(event) {
			s.duplicates++
			return EnqueueResult{Event: existing.event.Clone(), Duplicate: true}, nil
		}
		s.conflicts++
		return EnqueueResult{}, &ConflictError{ID: event.ID, Existing: existing.event.Clone()}
	}
	pending := s.pendingLocked()
	if pending >= s.queueCapacity {
		s.droppedFull++
		return EnqueueResult{}, ErrQueueFull
	}
	if err := s.maybeCompactLocked(); err != nil {
		return EnqueueResult{}, err
	}
	s.seq++
	record := diskRecord{Seq: s.seq, Op: "event", ID: event.ID, Event: &event, State: "pending"}
	if err := s.appendLocked(record); err != nil {
		s.seq-- // no in-memory visibility; a later restart may still replay a synced write
		return EnqueueResult{}, err
	}
	s.entries[event.ID] = &entry{event: event, seq: s.seq}
	s.order = append(s.order, event.ID)
	if len(s.order) > s.recentCapacity {
		// Retain every pending event. At least one delivered event must exist
		// because a full pending queue rejects new input before this point.
		remove := -1
		for i, id := range s.order {
			if s.entries[id].event.State == "delivered" {
				remove = i
				break
			}
		}
		if remove < 0 {
			return EnqueueResult{}, fmt.Errorf("internal error: no delivered event available for eviction")
		}
		delete(s.entries, s.order[remove])
		s.order = append(s.order[:remove], s.order[remove+1:]...)
	}
	s.accepted++
	s.signalLocked()
	for _, ch := range s.subscribers {
		select {
		case ch <- event.Clone():
		default:
			// Drop for this slow consumer instead of blocking durable ingestion.
		}
	}
	return EnqueueResult{Event: event.Clone()}, nil
}

func (s *Store) Ack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.storageErr != nil {
		return s.storageErr
	}
	e, ok := s.entries[id]
	if !ok {
		return ErrNotFound
	}
	if e.event.State == "delivered" {
		return nil
	}
	if err := s.maybeCompactLocked(); err != nil {
		return err
	}
	s.seq++
	record := diskRecord{Seq: s.seq, Op: "ack", ID: id, State: "delivered"}
	if err := s.appendLocked(record); err != nil {
		s.seq--
		return err
	}
	e.event.State = "delivered"
	s.acknowledged++
	return nil
}

func (s *Store) Peek() (model.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storageErr != nil {
		return model.Event{}, s.storageErr
	}
	if s.closed {
		return model.Event{}, ErrClosed
	}
	for _, id := range s.order {
		if e := s.entries[id]; e.event.State == "pending" {
			return e.event.Clone(), nil
		}
	}
	return model.Event{}, ErrNotFound
}

func (s *Store) Get(id string) (model.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		return model.Event{}, ErrNotFound
	}
	return e.event.Clone(), nil
}

type ListOptions struct {
	Limit int
	State string
	UID   string
}

// List returns newest events first, applying filters before the limit.
func (s *Store) List(options ListOptions) []model.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := options.Limit
	if limit <= 0 || limit > s.recentCapacity {
		limit = s.recentCapacity
	}
	result := make([]model.Event, 0, min(limit, len(s.order)))
	for i := len(s.order) - 1; i >= 0 && len(result) < limit; i-- {
		e := s.entries[s.order[i]].event
		if options.State != "" && e.State != options.State {
			continue
		}
		if options.UID != "" && e.UID != options.UID {
			continue
		}
		result = append(result, e.Clone())
	}
	return result
}

// Export returns all retained events in stable chronological order.
func (s *Store) Export() []model.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]model.Event, 0, len(s.order))
	for _, id := range s.order {
		result = append(result, s.entries[id].event.Clone())
	}
	return result
}

func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.pendingLocked()
	stats := Stats{
		Pending: pending, PendingCapacity: s.queueCapacity, Recent: len(s.order), RecentCapacity: s.recentCapacity,
		AcceptedTotal: s.accepted, DuplicateTotal: s.duplicates, ConflictTotal: s.conflicts,
		DroppedFullTotal: s.droppedFull, AcknowledgedTotal: s.acknowledged, LastSequence: s.seq, Durable: s.storageErr == nil && !s.closed,
	}
	if s.storageErr != nil {
		stats.StorageError = s.storageErr.Error()
	}
	for _, id := range s.order {
		e := s.entries[id].event
		if e.State == "pending" {
			stats.OldestPendingAge = time.Since(e.ReceivedAt).Round(time.Millisecond).String()
			break
		}
	}
	return stats
}

func (s *Store) pendingLocked() int {
	count := 0
	for _, e := range s.entries {
		if e.event.State == "pending" {
			count++
		}
	}
	return count
}

// Notify requests a forwarding pass. It never blocks and coalesces signals.
func (s *Store) Notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signalLocked()
}

func (s *Store) signalLocked() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Store) Notifications() <-chan struct{} { return s.notify }

// Subscribe returns a bounded live stream. If a consumer falls behind, events
// are skipped for that consumer; List provides a consistent retained snapshot.
func (s *Store) Subscribe(buffer int) (<-chan model.Event, func()) {
	_, ch, cancel := s.SubscribeRecent(buffer, 0)
	return ch, cancel
}

// SubscribeRecent takes the snapshot and installs the live subscription under
// one lock. Events accepted afterward appear only in the stream, even if the
// same identity was previously evicted and later re-ingested.
func (s *Store) SubscribeRecent(buffer, recentLimit int) ([]model.Event, <-chan model.Event, func()) {
	if buffer < 1 {
		buffer = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan model.Event, buffer)
	id := s.nextSubscriber
	s.nextSubscriber++
	s.subscribers[id] = ch
	if recentLimit < 0 {
		recentLimit = 0
	}
	if recentLimit > len(s.order) {
		recentLimit = len(s.order)
	}
	recent := make([]model.Event, 0, recentLimit)
	for _, id := range s.order[len(s.order)-recentLimit:] {
		recent = append(recent, s.entries[id].event.Clone())
	}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.mu.Lock()
			if _, ok := s.subscribers[id]; ok {
				delete(s.subscribers, id)
				close(ch)
			}
			s.mu.Unlock()
		})
	}
	return recent, ch, cancel
}

// SortIDs is used by tests and diagnostics to verify deterministic snapshots.
func (s *Store) SortIDs(ids []string) { sort.Strings(ids) }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for id, ch := range s.subscribers {
		close(ch)
		delete(s.subscribers, id)
	}
	if s.file != nil {
		if err := s.file.Sync(); err != nil {
			_ = s.file.Close()
			return err
		}
		return s.file.Close()
	}
	return nil
}

// DecodeRecord exposes no mutable store state; it exists to make malformed
// journal tests straightforward without depending on implementation files.
func DecodeRecord(reader io.Reader) error {
	var record diskRecord
	return json.NewDecoder(reader).Decode(&record)
}
