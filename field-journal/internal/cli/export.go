package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cec406/Projects/field-journal/internal/journal"
)

func runExport(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("export", stderr)
	path := databasePath(flags)
	format := flags.String("format", "json", "json, jsonl, or text")
	output := flags.String("output", "", "output file (default stdout; replaced atomically)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("export does not accept positional arguments")
	}
	*format = strings.ToLower(strings.TrimSpace(*format))
	if *format != "json" && *format != "jsonl" && *format != "text" {
		return errors.New("-format must be json, jsonl, or text")
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	entries, readErr := store.All()
	closeErr := store.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if *output == "" || *output == "-" {
		return writeExport(stdout, *format, entries)
	}
	journalPath, pathErr := filepath.Abs(*path)
	if pathErr != nil {
		return pathErr
	}
	exportPath, pathErr := filepath.Abs(*output)
	if pathErr != nil {
		return pathErr
	}
	if journalPath == exportPath {
		return errors.New("export output must not overwrite the source journal")
	}
	return atomicExport(*output, *format, entries)
}

func writeExport(destination io.Writer, format string, entries []journal.Entry) error {
	buffer := bufio.NewWriter(destination)
	switch format {
	case "json":
		encoder := json.NewEncoder(buffer)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(true)
		if err := encoder.Encode(map[string]any{"format_version": 1, "entries": entries}); err != nil {
			return err
		}
	case "jsonl":
		encoder := json.NewEncoder(buffer)
		encoder.SetEscapeHTML(true)
		for _, entry := range entries {
			if err := encoder.Encode(entry); err != nil {
				return err
			}
		}
	case "text":
		writer := tabwriter.NewWriter(buffer, 0, 4, 2, ' ', 0)
		fmt.Fprintln(writer, "STATUS\tCATEGORY\tOBSERVED (UTC)\tSITE\tAUTHOR\tSUMMARY\tEVENT ID")
		for _, entry := range entries {
			fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", entry.Status, entry.Category, entry.Timestamp.Format(time.RFC3339), entry.Site, entry.Author, entry.Summary, entry.ClientEventID)
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	default:
		return errors.New("unsupported export format")
	}
	if err := buffer.Flush(); err != nil {
		return fmt.Errorf("write export: %w", err)
	}
	return nil
}

func atomicExport(path, format string, entries []journal.Entry) (err error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("create temporary export: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		temporary.Close()
		if err != nil {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err = temporary.Chmod(0o640); err != nil {
		return fmt.Errorf("set export permissions: %w", err)
	}
	if err = writeExport(temporary, format, entries); err != nil {
		return err
	}
	if err = temporary.Sync(); err != nil {
		return fmt.Errorf("sync export: %w", err)
	}
	if err = temporary.Close(); err != nil {
		return fmt.Errorf("close export: %w", err)
	}
	if err = os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace export: %w", err)
	}
	// Persist the rename where the platform supports directory fsync.
	if dir, openErr := os.Open(directory); openErr == nil {
		syncErr := dir.Sync()
		closeErr := dir.Close()
		if syncErr != nil {
			return fmt.Errorf("sync export directory: %w", syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close export directory: %w", closeErr)
		}
	}
	return nil
}
