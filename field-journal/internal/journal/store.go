package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	eventVersion = 1
	eventCreate  = "entry_created"
	eventResolve = "entry_resolved"
	maxEventLine = 1024 * 1024
)

var (
	ErrStoreClosed      = errors.New("journal store is closed")
	ErrStoreUnavailable = errors.New("journal store is unavailable after a storage failure")
)

type storedRecord struct {
	entry       Entry
	fingerprint string
}

type resolution struct {
	ClientEventID string    `json:"client_event_id"`
	ResolvedAt    time.Time `json:"resolved_at"`
}

type diskEvent struct {
	Version     int         `json:"version"`
	Type        string      `json:"type"`
	RecordedAt  time.Time   `json:"recorded_at"`
	Entry       *Entry      `json:"entry,omitempty"`
	Fingerprint string      `json:"create_fingerprint,omitempty"`
	Resolution  *resolution `json:"resolution,omitempty"`
}

// Store is a single-process, append-only journal. Its mutex protects both the
// materialized state and the order of durable appends.
type Store struct {
	mu        sync.RWMutex
	path      string
	file      *os.File
	records   map[string]storedRecord
	lastEvent *time.Time
	closed    bool
	failed    error
}

// Open opens or creates a JSON Lines journal and replays it completely before
// serving requests. A malformed or unterminated final record is an error; it is
// never silently discarded.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("journal path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create journal directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o640)
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	s := &Store{path: path, file: file, records: make(map[string]storedRecord)}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, fmt.Errorf("seek journal: %w", err)
	}
	if err := s.replay(); err != nil {
		file.Close()
		return nil, fmt.Errorf("replay %s: %w", path, err)
	}
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		file.Close()
		return nil, fmt.Errorf("seek journal end: %w", err)
	}
	return s, nil
}

// Create durably appends an entry. Repeating the same canonical payload with
// the same client event ID returns the existing entry without another append.
func (s *Store) Create(in CreateInput) (Entry, bool, error) {
	normalized, err := NormalizeCreate(in)
	if err != nil {
		return Entry{}, false, err
	}
	fingerprint := fingerprint(normalized)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writableLocked(); err != nil {
		return Entry{}, false, err
	}
	if existing, ok := s.records[normalized.ClientEventID]; ok {
		if existing.fingerprint != fingerprint {
			return Entry{}, false, ErrConflict
		}
		return cloneEntry(existing.entry), false, nil
	}

	now := time.Now().UTC()
	entry := entryFromCreate(normalized, now)
	event := diskEvent{
		Version: eventVersion, Type: eventCreate, RecordedAt: now,
		Entry: &entry, Fingerprint: fingerprint,
	}
	if err := s.appendLocked(event); err != nil {
		return Entry{}, false, err
	}
	s.records[entry.ClientEventID] = storedRecord{entry: entry, fingerprint: fingerprint}
	s.setLastEventLocked(now)
	return cloneEntry(entry), true, nil
}

// Resolve marks an open entry resolved. Repeating a resolve is idempotent and
// does not append a second event.
func (s *Store) Resolve(id string, at time.Time) (Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Entry{}, errors.New("client event ID is required")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writableLocked(); err != nil {
		return Entry{}, err
	}
	record, ok := s.records[id]
	if !ok {
		return Entry{}, ErrNotFound
	}
	if record.entry.Status == StatusResolved {
		return cloneEntry(record.entry), nil
	}
	resolvedAt := at
	record.entry.Status = StatusResolved
	record.entry.ResolvedAt = &resolvedAt
	now := time.Now().UTC()
	event := diskEvent{
		Version: eventVersion, Type: eventResolve, RecordedAt: now,
		Resolution: &resolution{ClientEventID: id, ResolvedAt: at},
	}
	if err := s.appendLocked(event); err != nil {
		return Entry{}, err
	}
	s.records[id] = record
	s.setLastEventLocked(now)
	return cloneEntry(record.entry), nil
}

// Get returns a snapshot of an entry by client event ID.
func (s *Store) Get(id string) (Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Entry{}, ErrStoreClosed
	}
	record, ok := s.records[id]
	if !ok {
		return Entry{}, ErrNotFound
	}
	return cloneEntry(record.entry), nil
}

// List returns newest entries first, using client event ID as a tie-breaker.
func (s *Store) List(opts ListOptions) (ListResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ListResult{}, ErrStoreClosed
	}
	entries := make([]Entry, 0, len(s.records))
	for _, record := range s.records {
		entries = append(entries, cloneEntry(record.entry))
	}
	filtered := filterEntries(entries, opts)
	result := ListResult{Total: len(filtered), Limit: opts.Limit, Offset: opts.Offset}
	if result.Limit <= 0 {
		result.Limit = 100
	}
	if result.Limit > 500 {
		result.Limit = 500
	}
	if result.Offset < 0 {
		result.Offset = 0
	}
	if result.Offset >= len(filtered) {
		result.Entries = []Entry{}
		return result, nil
	}
	end := result.Offset + result.Limit
	if end > len(filtered) {
		end = len(filtered)
	}
	result.Entries = append([]Entry(nil), filtered[result.Offset:end]...)
	return result, nil
}

// All returns every entry in deterministic newest-first order.
func (s *Store) All() ([]Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ErrStoreClosed
	}
	entries := make([]Entry, 0, len(s.records))
	for _, record := range s.records {
		entries = append(entries, cloneEntry(record.entry))
	}
	return filterEntries(entries, ListOptions{}), nil
}

// Stats returns counts from the materialized state.
func (s *Store) Stats() (Stats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Stats{}, ErrStoreClosed
	}
	if s.failed != nil {
		return Stats{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, s.failed)
	}
	stats := Stats{Entries: len(s.records)}
	for _, record := range s.records {
		if record.entry.Status == StatusResolved {
			stats.Resolved++
		} else {
			stats.Open++
		}
	}
	if s.lastEvent != nil {
		last := *s.lastEvent
		stats.LastEvent = &last
	}
	return stats, nil
}

// Sync flushes the journal file to stable storage.
func (s *Store) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writableLocked(); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		s.failed = err
		return fmt.Errorf("%w: sync journal: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// Close syncs and closes the journal. It is safe to call more than once.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.file == nil {
		return nil
	}
	var errs []error
	if s.failed == nil {
		if err := s.file.Sync(); err != nil {
			errs = append(errs, fmt.Errorf("sync journal: %w", err))
		}
	}
	if err := s.file.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close journal: %w", err))
	}
	return errors.Join(errs...)
}

func (s *Store) writableLocked() error {
	if s.closed {
		return ErrStoreClosed
	}
	if s.failed != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, s.failed)
	}
	return nil
}

func (s *Store) appendLocked(event diskEvent) error {
	line, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode journal event: %w", err)
	}
	line = append(line, '\n')
	for len(line) > 0 {
		n, writeErr := s.file.Write(line)
		if n > 0 {
			line = line[n:]
		}
		if writeErr != nil {
			s.failed = writeErr
			return fmt.Errorf("%w: append journal event: %v", ErrStoreUnavailable, writeErr)
		}
		if n == 0 {
			s.failed = io.ErrShortWrite
			return fmt.Errorf("%w: append journal event: %v", ErrStoreUnavailable, io.ErrShortWrite)
		}
	}
	if err := s.file.Sync(); err != nil {
		s.failed = err
		return fmt.Errorf("%w: sync journal event: %v", ErrStoreUnavailable, err)
	}
	return nil
}

func (s *Store) setLastEventLocked(at time.Time) {
	if s.lastEvent == nil || at.After(*s.lastEvent) {
		copy := at
		s.lastEvent = &copy
	}
}

func (s *Store) replay() error {
	reader := bufio.NewReaderSize(s.file, 64*1024)
	lineNumber := 0
	for {
		line, err := readEventLine(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		lineNumber++
		if err != nil {
			return fmt.Errorf("line %d: %w", lineNumber, err)
		}
		if err := s.applyReplay(line); err != nil {
			return fmt.Errorf("line %d: %w", lineNumber, err)
		}
	}
}

func readEventLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > maxEventLine {
			return nil, errors.New("event exceeds 1 MiB limit")
		}
		line = append(line, fragment...)
		switch {
		case err == nil:
			line = bytes.TrimSuffix(line, []byte{'\n'})
			line = bytes.TrimSuffix(line, []byte{'\r'})
			if len(line) == 0 {
				return nil, errors.New("empty event")
			}
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 {
				return nil, io.EOF
			}
			return nil, errors.New("unterminated final event (possible partial write)")
		default:
			return nil, err
		}
	}
}

func (s *Store) applyReplay(line []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var event diskEvent
	if err := decoder.Decode(&event); err != nil {
		return fmt.Errorf("decode event: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("event contains trailing JSON")
	}
	if event.Version != eventVersion {
		return fmt.Errorf("unsupported event version %d", event.Version)
	}
	if event.RecordedAt.IsZero() {
		return errors.New("recorded_at is required")
	}
	event.RecordedAt = event.RecordedAt.UTC()

	switch event.Type {
	case eventCreate:
		if event.Entry == nil || event.Resolution != nil {
			return errors.New("invalid create event payload")
		}
		entry := *event.Entry
		input, err := NormalizeCreate(CreateInput{
			ClientEventID: entry.ClientEventID, Timestamp: entry.Timestamp,
			Site: entry.Site, Author: entry.Author, Category: entry.Category,
			Summary: entry.Summary, Details: entry.Details,
		})
		if err != nil {
			return fmt.Errorf("invalid created entry: %w", err)
		}
		if entry.Status != StatusOpen || entry.ResolvedAt != nil || !entry.CreatedAt.Equal(event.RecordedAt) {
			return errors.New("invalid create event state")
		}
		if event.Fingerprint != fingerprint(input) {
			return errors.New("create fingerprint mismatch")
		}
		if _, exists := s.records[input.ClientEventID]; exists {
			return errors.New("duplicate create event")
		}
		entry = entryFromCreate(input, event.RecordedAt)
		s.records[input.ClientEventID] = storedRecord{entry: entry, fingerprint: event.Fingerprint}
	case eventResolve:
		if event.Resolution == nil || event.Entry != nil || event.Fingerprint != "" {
			return errors.New("invalid resolve event payload")
		}
		record, exists := s.records[event.Resolution.ClientEventID]
		if !exists {
			return errors.New("resolve event references an unknown entry")
		}
		if record.entry.Status == StatusResolved {
			return errors.New("duplicate resolve event")
		}
		if event.Resolution.ResolvedAt.IsZero() {
			return errors.New("resolved_at is required")
		}
		resolvedAt := event.Resolution.ResolvedAt.UTC()
		record.entry.Status = StatusResolved
		record.entry.ResolvedAt = &resolvedAt
		s.records[event.Resolution.ClientEventID] = record
	default:
		return fmt.Errorf("unknown event type %q", event.Type)
	}
	s.setLastEventLocked(event.RecordedAt)
	return nil
}

func cloneEntry(entry Entry) Entry {
	if entry.ResolvedAt != nil {
		resolvedAt := *entry.ResolvedAt
		entry.ResolvedAt = &resolvedAt
	}
	return entry
}
