package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testInput(id string) CreateInput {
	return CreateInput{
		ClientEventID: id,
		Timestamp:     time.Date(2026, 10, 14, 7, 30, 0, 0, time.UTC),
		Site:          "Ridge Relay 4",
		Author:        "Caleb Clark",
		Category:      CategoryIssue,
		Summary:       "Backup link intermittent",
		Details:       "Observed three receive-noise bursts.",
	}
}

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, path
}

func lineCount(t *testing.T, path string) int {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Count(contents, []byte{'\n'})
}

func TestCreateReplayAndResolve(t *testing.T) {
	store, path := openTestStore(t)
	input := testInput("site-001")
	entry, created, err := store.Create(input)
	if err != nil || !created {
		t.Fatalf("Create = created %v, err %v", created, err)
	}
	if entry.Status != StatusOpen || !entry.Timestamp.Equal(input.Timestamp) || entry.CreatedAt.IsZero() {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	resolvedAt := time.Date(2026, 10, 14, 8, 0, 0, 0, time.FixedZone("field", -7*3600))
	resolved, err := store.Resolve(input.ClientEventID, resolvedAt)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Status != StatusResolved || resolved.ResolvedAt == nil || resolved.ResolvedAt.Location() != time.UTC {
		t.Fatalf("unexpected resolution: %+v", resolved)
	}
	stats, err := store.Stats()
	if err != nil || stats.Entries != 1 || stats.Open != 0 || stats.Resolved != 1 || stats.LastEvent == nil {
		t.Fatalf("Stats = %+v, %v", stats, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, err := reopened.Get(input.ClientEventID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusResolved || got.ResolvedAt == nil || !got.ResolvedAt.Equal(resolvedAt) || got.Details != input.Details {
		t.Fatalf("replayed entry = %+v", got)
	}
	if lineCount(t, path) != 2 {
		t.Fatalf("got %d events, want 2", lineCount(t, path))
	}
}

func TestCreateIdempotencySurvivesResolutionAndReopen(t *testing.T) {
	store, path := openTestStore(t)
	input := testInput("retry-001")
	original, created, err := store.Create(input)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	if _, err := store.Resolve(input.ClientEventID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	retry, created, err := store.Create(input)
	if err != nil {
		t.Fatalf("idempotent retry after resolve: %v", err)
	}
	if created || retry.Status != StatusResolved || !retry.CreatedAt.Equal(original.CreatedAt) {
		t.Fatalf("retry = %+v, created %v", retry, created)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, created, err := reopened.Create(input); err != nil || created {
		t.Fatalf("retry after reopen: created %v, err %v", created, err)
	}
	if got := lineCount(t, path); got != 2 {
		t.Fatalf("retries appended events: got %d lines, want 2", got)
	}
}

func TestCreateConflictDoesNotMutateEntry(t *testing.T) {
	store, path := openTestStore(t)
	input := testInput("conflict-001")
	if _, _, err := store.Create(input); err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.Summary = "A different payload"
	if _, _, err := store.Create(changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("Create conflict error = %v", err)
	}
	got, err := store.Get(input.ClientEventID)
	if err != nil || got.Summary != input.Summary {
		t.Fatalf("entry changed after conflict: %+v, %v", got, err)
	}
	if got := lineCount(t, path); got != 1 {
		t.Fatalf("conflict appended data: %d lines", got)
	}
}

func TestConcurrentIdenticalCreateAppendsOnce(t *testing.T) {
	store, path := openTestStore(t)
	const workers = 40
	input := testInput("concurrent-001")
	start := make(chan struct{})
	errs := make(chan error, workers)
	var createdCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			entry, created, err := store.Create(input)
			if err != nil {
				errs <- err
				return
			}
			if entry.ClientEventID != input.ClientEventID {
				errs <- fmt.Errorf("unexpected entry ID %q", entry.ClientEventID)
			}
			if created {
				createdCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if got := createdCount.Load(); got != 1 {
		t.Fatalf("created count = %d, want 1", got)
	}
	if got := lineCount(t, path); got != 1 {
		t.Fatalf("log lines = %d, want 1", got)
	}
}

func TestConcurrentIndependentWritesAndReads(t *testing.T) {
	store, path := openTestStore(t)
	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			input := testInput(fmt.Sprintf("parallel-%03d", i))
			if _, _, err := store.Create(input); err != nil {
				errs <- err
				return
			}
			if _, err := store.Get(input.ClientEventID); err != nil {
				errs <- err
			}
			if _, err := store.List(ListOptions{Limit: 100}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	stats, err := store.Stats()
	if err != nil || stats.Entries != workers {
		t.Fatalf("Stats = %+v, %v", stats, err)
	}
	if got := lineCount(t, path); got != workers {
		t.Fatalf("log lines = %d, want %d", got, workers)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("concurrent log does not replay: %v", err)
	}
	defer reopened.Close()
}

func validCreateLine(t *testing.T) []byte {
	t.Helper()
	input := testInput("replay-001")
	entry := entryFromCreate(input, time.Date(2026, 10, 14, 7, 31, 0, 0, time.UTC))
	event := diskEvent{Version: eventVersion, Type: eventCreate, RecordedAt: entry.CreatedAt, Entry: &entry, Fingerprint: fingerprint(input)}
	line, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return append(line, '\n')
}

func TestOpenRejectsCorruptLogs(t *testing.T) {
	valid := validCreateLine(t)
	var mismatched diskEvent
	if err := json.Unmarshal(valid, &mismatched); err != nil {
		t.Fatal(err)
	}
	mismatched.Fingerprint = strings.Repeat("0", 64)
	mismatchLine, _ := json.Marshal(mismatched)

	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"invalid JSON", []byte("not-json\n"), "decode event"},
		{"empty record", []byte("\n"), "empty event"},
		{"unterminated final record", bytes.TrimSuffix(valid, []byte{'\n'}), "unterminated final event"},
		{"unknown type", []byte("{\"version\":1,\"type\":\"mystery\",\"recorded_at\":\"2026-10-14T07:31:00Z\"}\n"), "unknown event type"},
		{"unsupported version", []byte("{\"version\":2,\"type\":\"entry_created\",\"recorded_at\":\"2026-10-14T07:31:00Z\"}\n"), "unsupported event version"},
		{"unknown field", append(bytes.TrimSuffix(bytes.TrimSuffix(bytes.Clone(valid), []byte{'\n'}), []byte{'}'}), []byte(",\"unexpected\":true}\n")...), "decode event"},
		{"dangling resolution", []byte("{\"version\":1,\"type\":\"entry_resolved\",\"recorded_at\":\"2026-10-14T07:31:00Z\",\"resolution\":{\"client_event_id\":\"missing\",\"resolved_at\":\"2026-10-14T08:00:00Z\"}}\n"), "unknown entry"},
		{"fingerprint mismatch", append(mismatchLine, '\n'), "fingerprint mismatch"},
		{"trailing JSON", append(bytes.TrimSuffix(bytes.Clone(valid), []byte{'\n'}), []byte(" {}\n")...), "trailing JSON"},
		{"duplicate create", append(bytes.Clone(valid), valid...), "duplicate create event"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal.jsonl")
			if err := os.WriteFile(path, test.data, 0o640); err != nil {
				t.Fatal(err)
			}
			store, err := Open(path)
			if err == nil {
				store.Close()
				t.Fatal("Open accepted corrupt journal")
			}
			if !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "line 1") && test.name != "duplicate create" {
				t.Fatalf("error %q does not contain %q and line context", err, test.want)
			}
		})
	}
}

func TestOpenReportsCorrectCorruptLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	data := append(validCreateLine(t), []byte("{broken\n")...)
	if err := os.WriteFile(path, data, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("Open error = %v, want line 2", err)
	}
}

func TestListFiltersOrderingAndPagination(t *testing.T) {
	store, _ := openTestStore(t)
	base := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	inputs := []CreateInput{
		{ClientEventID: "b-tie", Timestamp: base, Site: "North", Author: "Caleb", Category: CategoryNote, Summary: "Generator inspection"},
		{ClientEventID: "a-tie", Timestamp: base, Site: "North", Author: "Caleb", Category: CategoryIssue, Summary: "Battery alarm"},
		{ClientEventID: "older", Timestamp: base.Add(-time.Hour), Site: "South", Author: "Rivera", Category: CategoryHandoff, Summary: "Shift handoff", Details: "Fuel gauge reads half"},
		{ClientEventID: "newer", Timestamp: base.Add(time.Hour), Site: "North", Author: "Rivera", Category: CategoryMaintenance, Summary: "Replace air filter"},
	}
	for _, input := range inputs {
		if _, _, err := store.Create(input); err != nil {
			t.Fatal(err)
		}
	}
	result, err := store.List(ListOptions{Site: "north", Limit: 1, Offset: 1})
	if err != nil || result.Total != 3 || len(result.Entries) != 1 || result.Entries[0].ClientEventID != "a-tie" {
		t.Fatalf("paged site filter = %+v, %v", result, err)
	}
	result, err = store.List(ListOptions{Query: "FUEL", Author: "rivera"})
	if err != nil || result.Total != 1 || result.Entries[0].ClientEventID != "older" {
		t.Fatalf("query/author filter = %+v, %v", result, err)
	}
	since, until := base, base
	result, err = store.List(ListOptions{Since: &since, Until: &until, Limit: 10})
	if err != nil || result.Total != 2 || result.Entries[0].ClientEventID != "a-tie" || result.Entries[1].ClientEventID != "b-tie" {
		t.Fatalf("time/order filter = %+v, %v", result, err)
	}
	result, err = store.List(ListOptions{Offset: 100})
	if err != nil || result.Entries == nil || len(result.Entries) != 0 || result.Total != 4 {
		t.Fatalf("offset beyond end = %+v, %v", result, err)
	}
}

func TestResolveIsIdempotentAndValidatesExistence(t *testing.T) {
	store, path := openTestStore(t)
	if _, err := store.Resolve("missing", time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Resolve error = %v", err)
	}
	input := testInput("resolve-twice")
	if _, _, err := store.Create(input); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	first, err := store.Resolve(input.ClientEventID, at)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Resolve(input.ClientEventID, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !second.ResolvedAt.Equal(*first.ResolvedAt) || lineCount(t, path) != 2 {
		t.Fatalf("second resolution appended or changed timestamp: %+v", second)
	}
}

func TestSeedIsRepeatable(t *testing.T) {
	store, path := openTestStore(t)
	entries, err := Seed(store)
	if err != nil || len(entries) != 6 {
		t.Fatalf("Seed = %d entries, %v", len(entries), err)
	}
	if _, err := Seed(store); err != nil {
		t.Fatalf("repeat Seed: %v", err)
	}
	stats, _ := store.Stats()
	if stats.Entries != 6 || stats.Resolved != 2 || stats.Open != 4 {
		t.Fatalf("seed stats = %+v", stats)
	}
	if got := lineCount(t, path); got != 8 {
		t.Fatalf("repeat seed appended events: %d lines", got)
	}
}

func TestStorageFailureMarksWritesAndHealthUnavailable(t *testing.T) {
	store, path := openTestStore(t)
	if _, _, err := store.Create(testInput("before-failure")); err != nil {
		t.Fatal(err)
	}
	if err := store.file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create(testInput("failed-write")); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("failed append = %v, want ErrStoreUnavailable", err)
	}
	if _, err := store.Stats(); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("Stats after failed append = %v, want ErrStoreUnavailable", err)
	}
	if _, _, err := store.Create(testInput("second-write")); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("subsequent append = %v, want ErrStoreUnavailable", err)
	}
	if got := lineCount(t, path); got != 1 {
		t.Fatalf("failed writes changed log: %d lines", got)
	}
}

func TestClosedStoreRejectsOperations(t *testing.T) {
	store, _ := openTestStore(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := store.Get("anything"); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("Get after close = %v", err)
	}
	if _, _, err := store.Create(testInput("closed")); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("Create after close = %v", err)
	}
}
