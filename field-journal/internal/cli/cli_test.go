package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cec406/Projects/field-journal/internal/journal"
)

func runCommand(args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	err := Run(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestCLIOfflineWorkflow(t *testing.T) {
	directory := t.TempDir()
	database := filepath.Join(directory, "operations.jsonl")
	base := []string{"add", "-db", database, "-id", "cli-001", "-at", "2026-10-14T07:30:00Z", "-site", "Ridge Relay 4", "-author", "Caleb Clark", "-category", "issue", "-summary", "Backup link intermittent", "-details", "Three bursts."}
	stdout, _, err := runCommand(append(append([]string{}, base...), "-json")...)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	var entry journal.Entry
	if err := json.Unmarshal([]byte(stdout), &entry); err != nil || entry.Status != journal.StatusOpen {
		t.Fatalf("add JSON = %+v, %v; raw %s", entry, err, stdout)
	}
	stdout, _, err = runCommand(base...)
	if err != nil || !strings.Contains(stdout, "no duplicate") {
		t.Fatalf("idempotent add = %q, %v", stdout, err)
	}
	changed := append([]string{}, base...)
	for i := range changed {
		if changed[i] == "Backup link intermittent" {
			changed[i] = "Different"
		}
	}
	if _, _, err := runCommand(changed...); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("conflict error = %v", err)
	}

	stdout, _, err = runCommand("list", "-db", database, "-status", "open", "-json")
	if err != nil {
		t.Fatal(err)
	}
	var list journal.ListResult
	if err := json.Unmarshal([]byte(stdout), &list); err != nil || list.Total != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	stdout, _, err = runCommand("resolve", "-db", database, "-at", "2026-10-14T08:00:00Z", "-json", "cli-001")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stdout), &entry); err != nil || entry.Status != journal.StatusResolved {
		t.Fatalf("resolve = %+v, %v", entry, err)
	}
	stdout, _, err = runCommand("get", "-db", database, "cli-001")
	if err != nil || !strings.Contains(stdout, "resolved") || !strings.Contains(stdout, "Three bursts.") {
		t.Fatalf("get = %q, %v", stdout, err)
	}

	exportPath := filepath.Join(directory, "snapshot.json")
	if err := os.WriteFile(exportPath, []byte("old snapshot"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCommand("export", "-db", database, "-output", exportPath); err != nil {
		t.Fatalf("export: %v", err)
	}
	contents, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		FormatVersion int             `json:"format_version"`
		Entries       []journal.Entry `json:"entries"`
	}
	if err := json.Unmarshal(contents, &snapshot); err != nil || snapshot.FormatVersion != 1 || len(snapshot.Entries) != 1 || snapshot.Entries[0].Status != journal.StatusResolved {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	temporary, err := filepath.Glob(filepath.Join(directory, ".snapshot.json-*"))
	if err != nil || len(temporary) != 0 {
		t.Fatalf("temporary exports left behind: %v, %v", temporary, err)
	}
}

func TestCLIExportFormatsAndSourceProtection(t *testing.T) {
	directory := t.TempDir()
	database := filepath.Join(directory, "journal.jsonl")
	if _, _, err := runCommand("seed", "-db", database); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runCommand("export", "-db", database, "-format", "jsonl")
	if err != nil || len(strings.Split(strings.TrimSpace(stdout), "\n")) != 6 {
		t.Fatalf("JSON Lines export has %d lines, %v", len(strings.Split(strings.TrimSpace(stdout), "\n")), err)
	}
	stdout, _, err = runCommand("export", "-db", database, "-format", "text")
	if err != nil || !strings.Contains(stdout, "Ridge Relay 4") || !strings.Contains(stdout, "EVENT ID") {
		t.Fatalf("text export = %q, %v", stdout, err)
	}
	if _, _, err := runCommand("export", "-db", database, "-output", database); err == nil || !strings.Contains(err.Error(), "must not overwrite") {
		t.Fatalf("source overwrite error = %v", err)
	}
	if _, _, err := runCommand("export", "-db", database, "-format", "xml"); err == nil {
		t.Fatal("unsupported export format accepted")
	}
}

func TestCLIHelpAndValidation(t *testing.T) {
	stdout, _, err := runCommand("help")
	if err != nil || !strings.Contains(stdout, "serve") || !strings.Contains(stdout, "export") {
		t.Fatalf("help = %q, %v", stdout, err)
	}
	if _, _, err := runCommand("unknown"); err == nil {
		t.Fatal("unknown command accepted")
	}
	database := filepath.Join(t.TempDir(), "validation.jsonl")
	if _, _, err := runCommand("add", "-db", database, "-id", "missing-required-fields"); err == nil {
		t.Fatal("invalid add accepted")
	}
	if _, _, err := runCommand("list", "-limit", "501"); err == nil {
		t.Fatal("invalid limit accepted")
	}
	if _, _, err := runCommand("resolve", "-db", database, "missing"); err == nil {
		t.Fatal("missing journal entry accepted")
	}
}

func TestLoopbackAddressClassification(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		if !isLoopbackAddress(address) {
			t.Errorf("%s should be loopback", address)
		}
	}
	for _, address := range []string{":8080", "0.0.0.0:8080", "192.0.2.1:8080", "bad"} {
		if isLoopbackAddress(address) {
			t.Errorf("%s should not be loopback", address)
		}
	}
}
