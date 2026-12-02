// Package cli implements offline command-line operations for Field Journal.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/cec406/Projects/field-journal/internal/journal"
	"github.com/cec406/Projects/field-journal/internal/server"
)

const defaultDatabase = "field-journal.jsonl"

// Main runs a command and returns a process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if err := Run(args, stdout, stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "fieldjournal: %v\n", err)
		return 1
	}
	return 0
}

// Run dispatches a Field Journal command.
func Run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errors.New("a command is required")
	}
	command := args[0]
	rest := args[1:]
	switch command {
	case "serve":
		return runServe(rest, stderr)
	case "add":
		return runAdd(rest, stdout, stderr)
	case "list":
		return runList(rest, stdout, stderr)
	case "get":
		return runGet(rest, stdout, stderr)
	case "resolve":
		return runResolve(rest, stdout, stderr)
	case "export":
		return runExport(rest, stdout, stderr)
	case "seed":
		return runSeed(rest, stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return nil
	default:
		usage(stderr)
		return fmt.Errorf("unknown command %q", command)
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `Field Journal — durable local operations notes

Usage:
  fieldjournal <command> [options]

Commands:
  serve     Run the local REST API and embedded dashboard
  add       Append an operational entry with a stable client event ID
  list      List and filter entries
  get       Show one entry by client event ID
  resolve   Mark an open entry resolved
  export    Export the complete journal as JSON, JSON Lines, or text
  seed      Add deterministic synthetic field entries
  help      Show this help

Common options:
  -db PATH       Journal file (default ./field-journal.jsonl;
                 or set FIELDJOURNAL_DB)
  -json          Machine-readable output for add, list, get, resolve, seed

Quick start:
  fieldjournal seed -db ./field-journal.jsonl
  fieldjournal list -db ./field-journal.jsonl
  fieldjournal serve -db ./field-journal.jsonl -addr 127.0.0.1:8080
  # Stop the server before running more CLI operations on this journal.

Run 'fieldjournal <command> -h' for command-specific options.`)
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return flags
}

func databasePath(flags *flag.FlagSet) *string {
	defaultPath := os.Getenv("FIELDJOURNAL_DB")
	if defaultPath == "" {
		defaultPath = defaultDatabase
	}
	return flags.String("db", defaultPath, "journal JSON Lines file")
}

func openStore(path string) (*journal.Store, error) {
	store, err := journal.Open(path)
	if err != nil {
		return nil, err
	}
	return store, nil
}

func closeStore(store *journal.Store, errp *error) {
	if err := store.Close(); err != nil && *errp == nil {
		*errp = err
	}
}

func runAdd(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("add", stderr)
	path := databasePath(flags)
	id := flags.String("id", "", "stable caller-supplied client event ID (required)")
	at := flags.String("at", time.Now().UTC().Format(time.RFC3339), "observation time in RFC 3339 format")
	site := flags.String("site", "", "operational site (required)")
	author := flags.String("author", "", "entry author (required)")
	category := flags.String("category", journal.CategoryNote, "note, issue, maintenance, or handoff")
	summary := flags.String("summary", "", "short operational summary (required)")
	details := flags.String("details", "", "full operational context")
	asJSON := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("add does not accept positional arguments")
	}
	timestamp, err := time.Parse(time.RFC3339, *at)
	if err != nil {
		return errors.New("-at must be an RFC 3339 timestamp")
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	entry, created, err := store.Create(journal.CreateInput{
		ClientEventID: *id, Timestamp: timestamp, Site: *site, Author: *author,
		Category: *category, Summary: *summary, Details: *details,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, entry)
	}
	state := "existing entry returned (no duplicate appended)"
	if created {
		state = "entry appended and synced"
	}
	fmt.Fprintf(stdout, "%s\n", state)
	writeEntryText(stdout, entry)
	return nil
}

func runList(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("list", stderr)
	path := databasePath(flags)
	query := flags.String("q", "", "case-insensitive text search")
	site := flags.String("site", "", "exact site filter")
	author := flags.String("author", "", "exact author filter")
	category := flags.String("category", "", "category filter")
	status := flags.String("status", "", "open or resolved")
	since := flags.String("since", "", "inclusive RFC 3339 lower time bound")
	until := flags.String("until", "", "inclusive RFC 3339 upper time bound")
	limit := flags.Int("limit", 100, "maximum entries, 1-500")
	asJSON := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *limit < 1 || *limit > 500 {
		return errors.New("list requires no positional arguments and -limit between 1 and 500")
	}
	opts := journal.ListOptions{Query: *query, Site: *site, Author: *author, Category: *category, Status: *status, Limit: *limit}
	if opts.Since, err = parseCLITime(*since, "-since"); err != nil {
		return err
	}
	if opts.Until, err = parseCLITime(*until, "-until"); err != nil {
		return err
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	result, err := store.List(opts)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, result)
	}
	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "STATUS\tCATEGORY\tOBSERVED (UTC)\tSITE\tSUMMARY\tEVENT ID")
	for _, entry := range result.Entries {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n", entry.Status, entry.Category, entry.Timestamp.Format(time.RFC3339), entry.Site, entry.Summary, entry.ClientEventID)
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\n%d of %d matching entries\n", len(result.Entries), result.Total)
	return nil
}

func runGet(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("get", stderr)
	path := databasePath(flags)
	asJSON := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: fieldjournal get [-db PATH] [-json] CLIENT_EVENT_ID")
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	entry, err := store.Get(flags.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, entry)
	}
	writeEntryText(stdout, entry)
	return nil
}

func runResolve(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("resolve", stderr)
	path := databasePath(flags)
	at := flags.String("at", "", "resolution time in RFC 3339 format (default now)")
	asJSON := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: fieldjournal resolve [-db PATH] [-at TIME] [-json] CLIENT_EVENT_ID")
	}
	var resolvedAt time.Time
	if *at != "" {
		resolvedAt, err = time.Parse(time.RFC3339, *at)
		if err != nil {
			return errors.New("-at must be an RFC 3339 timestamp")
		}
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	entry, err := store.Resolve(flags.Arg(0), resolvedAt)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, entry)
	}
	fmt.Fprintln(stdout, "entry resolved (or already resolved)")
	writeEntryText(stdout, entry)
	return nil
}

func runSeed(args []string, stdout, stderr io.Writer) (err error) {
	flags := newFlagSet("seed", stderr)
	path := databasePath(flags)
	asJSON := flags.Bool("json", false, "write JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("seed does not accept positional arguments")
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	entries, err := journal.Seed(store)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, map[string]any{"entries": entries, "count": len(entries)})
	}
	fmt.Fprintf(stdout, "Seeded %d synthetic entries in %s (existing IDs left intact).\n", len(entries), *path)
	return nil
}

func runServe(args []string, stderr io.Writer) (err error) {
	flags := newFlagSet("serve", stderr)
	path := databasePath(flags)
	address := flags.String("addr", "127.0.0.1:8080", "HTTP listen address")
	shutdownTimeout := flags.Duration("shutdown-timeout", 10*time.Second, "graceful HTTP shutdown timeout")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("serve does not accept positional arguments")
	}
	store, err := openStore(*path)
	if err != nil {
		return err
	}
	defer closeStore(store, &err)
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer listener.Close()
	if !isLoopbackAddress(*address) {
		fmt.Fprintln(stderr, "WARNING: listening beyond loopback; Field Journal has no authentication or TLS. Use a trusted network or an authenticating reverse proxy.")
	}
	fmt.Fprintf(stderr, "Field Journal listening on http://%s\nJournal: %s\n", listener.Addr(), *path)

	httpServer := server.NewHTTPServer(listener.Addr().String(), store)
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- httpServer.Serve(listener) }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case serveErr := <-serveErrors:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return serveErr
	case <-ctx.Done():
		fmt.Fprintln(stderr, "Shutting down gracefully…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), *shutdownTimeout)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		serveErr := <-serveErrors
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	}
}

func isLoopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func parseCLITime(raw, name string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC 3339 timestamp", name)
	}
	value = value.UTC()
	return &value, nil
}

func writeEntryText(w io.Writer, entry journal.Entry) {
	fmt.Fprintf(w, "  Event ID:  %s\n  Status:    %s\n  Category:  %s\n  Observed:  %s\n  Site:      %s\n  Author:    %s\n  Summary:   %s\n", entry.ClientEventID, entry.Status, entry.Category, entry.Timestamp.Format(time.RFC3339), entry.Site, entry.Author, entry.Summary)
	if entry.ResolvedAt != nil {
		fmt.Fprintf(w, "  Resolved:  %s\n", entry.ResolvedAt.Format(time.RFC3339))
	}
	if entry.Details != "" {
		fmt.Fprintf(w, "  Details:   %s\n", entry.Details)
	}
}

func writeIndentedJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(true)
	return encoder.Encode(value)
}
