# Field Journal

Field Journal is a dependency-free, local-first operations log for people working away from reliable infrastructure. It keeps notes, issues, maintenance activity, and shift handoffs in a durable local event journal, with both an offline CLI and an embedded browser dashboard.

This is **single-node software**, deliberately. It is useful on a field laptop, a local controller, or one trusted operations host. It does not pretend to provide distributed replication, multi-writer consensus, or a cloud backup service.

![Field Journal dashboard showing six synthetic operations entries and a local entry form](docs/dashboard.webp)

## Why it exists

Field handoffs fail when context lives in a chat window, a disconnected SaaS session, or an operator's memory. Field Journal emphasizes four practical properties:

- **Local-first capture:** the CLI reads and writes the journal directly; no network stack is needed for add, list, resolve, seed, or export.
- **Safe retries:** a caller-supplied client event ID and canonical payload fingerprint make create retries idempotent.
- **Inspectable history:** every mutation is a JSON Lines event, synced before success is returned. Reopening replays the entire log and rejects malformed or partial records.
- **Reproducible deployment:** Go 1.23 language compatibility, standard library only, embedded browser assets, and deterministic synthetic samples. No package downloads, CDN, JavaScript build, code generation, or external service is required.

## Quick start

Requires a Go toolchain supporting Go 1.23.

```sh
# Add six explicitly synthetic entries; two are resolved.
go run ./cmd/fieldjournal seed -db ./field-journal.jsonl

# Start the loopback-only web service.
go run ./cmd/fieldjournal serve -db ./field-journal.jsonl
```

Open <http://127.0.0.1:8080>. The dashboard supports search, status/category filters, pagination, full entry detail, new entries, and resolution. It makes no external requests.

Stop the server before using direct CLI mutations: the journal deliberately permits only one process at a time. Then try the offline workflow:

```sh
go run ./cmd/fieldjournal add \
  -db ./field-journal.jsonl \
  -id ridge-20261014-0042 \
  -at 2026-10-14T14:42:00Z \
  -site "Ridge Relay 4" \
  -author "Caleb Clark" \
  -category issue \
  -summary "Battery temperature above baseline" \
  -details "49 C at the north bank. Fan is running; recheck in 20 minutes."

go run ./cmd/fieldjournal list -db ./field-journal.jsonl -status open
go run ./cmd/fieldjournal get -db ./field-journal.jsonl ridge-20261014-0042
go run ./cmd/fieldjournal resolve -db ./field-journal.jsonl ridge-20261014-0042
go run ./cmd/fieldjournal export -db ./field-journal.jsonl -output handoff.json
```

Set `FIELDJOURNAL_DB` to avoid repeating `-db`. Add `-json` to `add`, `list`, `get`, `resolve`, or `seed` for machine-readable output. Run `fieldjournal <command> -h` for all flags.

**Retry rule:** retain the same `-id` and the same complete create payload, including `-at`. A retry of that command returns the existing entry without appending a duplicate. Reusing the ID with any different canonical create field returns a conflict. The browser generates a stable ID and retains it after a failed submission; it generates a new ID only after acknowledgment.

## Commands

| Command | Purpose |
| --- | --- |
| `serve` | Serve the REST API and embedded UI; defaults to `127.0.0.1:8080`. Handles SIGINT/SIGTERM with graceful shutdown. |
| `add` | Validate, append, and fsync an open entry. Requires a stable client event ID, timestamp, site, author, category, and summary. |
| `list` | Filter by text, site, author, category, status, and inclusive time bounds. Newest first with deterministic ID tie-breaking. |
| `get` | Read one entry by client event ID. |
| `resolve` | Mark an entry resolved. Repeating this operation is idempotent. |
| `export` | Export the current materialized view as indented JSON, JSON Lines, or text. File output uses a same-directory temporary file, fsync, and atomic rename. |
| `seed` | Insert the deterministic synthetic Ridge Relay/North Depot scenario. Safe to repeat. |

Exports are **snapshots**, not replacements for the event log and not an import format. For a raw backup, stop the process and copy the `.jsonl` journal. Export refuses to overwrite its source journal.

## HTTP API

All API responses are JSON. Errors have a consistent shape:

```json
{"error":{"code":"validation_error","message":"summary is required"}}
```

| Method and path | Behavior |
| --- | --- |
| `GET /healthz` | Local health, server time, entry/open/resolved counts, and last event time. |
| `GET /api/v1/entries` | List entries; supports `q`, `site`, `author`, `category`, `status`, `since`, `until`, `limit`, and `offset`. |
| `POST /api/v1/entries` | Create an entry; returns `201` when appended and `200` for an identical retry. |
| `GET /api/v1/entries/{id}` | Get one entry. |
| `POST /api/v1/entries/{id}/resolve` | Resolve with `{}` for server time or `{"resolved_at":"RFC3339"}`. |
| `GET /`, `/app.js`, `/style.css` | Embedded dashboard assets. |

List time bounds are inclusive RFC 3339 timestamps. `limit` defaults to 100 and may be at most 500; `offset` defaults to zero. The response includes `entries`, `total`, `limit`, and `offset`.

### Create and safely retry

```sh
curl -i http://127.0.0.1:8080/api/v1/entries \
  -H 'Content-Type: application/json' \
  --data '{
    "client_event_id": "handoff-20261014-001",
    "timestamp": "2026-10-14T16:00:00Z",
    "site": "North Depot",
    "author": "Caleb Clark",
    "category": "handoff",
    "summary": "Day shift handoff complete",
    "details": "Offline queue is empty. Spare controller is in cabinet C3."
  }'
```

Repeating the exact request returns `200` with `"created":false`. Changing any create field while retaining `handoff-20261014-001` returns `409` with error code `id_conflict`. Resolution state does not invalidate a later identical create retry: the existing resolved entry is returned without another create event.

```sh
curl 'http://127.0.0.1:8080/api/v1/entries?site=North%20Depot&status=open&limit=50'
curl http://127.0.0.1:8080/api/v1/entries/handoff-20261014-001
curl http://127.0.0.1:8080/api/v1/entries/handoff-20261014-001/resolve \
  -H 'Content-Type: application/json' --data '{}'
```

Mutation requests require `Content-Type: application/json`, reject unknown fields and trailing JSON, and have a 64 KiB body limit. The HTTP server applies read-header, read, write, and idle timeouts.

## Data model and validation

Categories are `note`, `issue`, `maintenance`, and `handoff`. Entries begin `open` and can transition to `resolved`. Create fields are immutable; resolution appends a separate event rather than rewriting history.

Validation includes:

- client event ID: 1–128 characters, starting with a letter or number; remaining characters may be letters, numbers, `.`, `_`, `:`, or `-`;
- required RFC 3339 observation timestamp, normalized to UTC;
- nonempty site, author, and summary;
- site/author up to 120 Unicode characters, summary up to 240, details up to 16,384;
- one of the four defined categories.

Leading/trailing whitespace is removed, category case is normalized, and timestamps are converted to UTC before the idempotency fingerprint is calculated. `created_at` records local server receipt time; `timestamp` is the caller's observation time and is not assumed to be monotonic.

## Storage architecture

```text
cmd/fieldjournal/          Process entry point
internal/cli/              Offline commands, text/JSON output, atomic exports
internal/journal/          Domain validation, event store, replay, samples
internal/server/           REST routing, security headers, HTTP limits
internal/server/web/       Embedded accessible HTML/CSS/vanilla JavaScript
```

`journal.Store` uses one `sync.RWMutex` to serialize appends and protect the in-memory materialized view. A create or resolve follows this order:

1. Validate and canonicalize input; check current state under the write lock.
2. Encode one versioned event as one JSON line and append it.
3. Call `fsync` on the journal file.
4. Update memory and return success.

A failed append/sync poisons the store against further writes rather than risking events after a damaged tail. Reopen the file to recover a consistent view. Every open replays from byte zero with strict JSON decoding, event-version checks, payload checks, state-transition checks, and create-fingerprint verification. Each event is limited to 1 MiB. Empty records, unknown fields/types, duplicate transitions, dangling resolutions, fingerprint mismatches, and an unterminated final event all fail startup with line context. There is no silent truncation or automatic repair.

A create event resembles:

```json
{"version":1,"type":"entry_created","recorded_at":"2026-10-14T07:31:00Z","entry":{"client_event_id":"ridge-001","timestamp":"2026-10-14T07:30:00Z","site":"Ridge Relay 4","author":"Caleb Clark","category":"issue","status":"open","summary":"Backup link intermittent","details":"Three bursts.","created_at":"2026-10-14T07:31:00Z"},"create_fingerprint":"…"}
```

The fingerprint is a SHA-256 integrity/idempotency mechanism, **not** a signature or proof of authorship. JSON Lines makes records inspectable, but application-level event decoding should still be used for backups and compatibility checks.

## Security and operating limits

- The listen default is loopback. There is no authentication, authorization, TLS, rate limiter, audit identity, or encryption at rest. Binding to another address prints a warning; use an authenticating TLS reverse proxy and a trusted network if remote access is truly required.
- The UI sets a restrictive same-origin Content Security Policy, `nosniff`, no-referrer, and no-store headers. No CORS opt-in is provided. These are useful browser controls, not a substitute for authentication.
- **Only one process may open a journal at a time.** There is no inter-process lock. Do not run CLI mutations against a file while `serve` has it open, and do not place the live journal on a network filesystem. Independent read/export commands should also be run only against a quiesced file for a point-in-time operational backup.
- Durability depends on the host filesystem and hardware honoring `fsync`. Directory syncing is performed for atomic export renames; initial journal directory creation is not a high-assurance crash-consistency protocol.
- The complete log is replayed into memory at startup. This is appropriate for a single field node, not an unbounded multi-tenant event platform. There is no compaction, automatic rotation, import, remote replication, or role-based access control.
- Browser drafts are not persisted to `localStorage`; an unsent form survives a failed request while the page remains open, not a browser restart. “Offline” means no Internet or remote API is required—the local CLI or local server must still be running.
- Corrupt journals fail closed. Restore a known-good backup or perform a reviewed manual repair; do not simply delete the last line without understanding the operational record.

## Verification

The test suite covers normalization and validation; durable create/reopen/resolve replay; same-ID retries before and after resolution; conflicts; malformed and truncated logs; deterministic filtering and pagination; repeatable samples; CLI workflows and atomic export; dashboard/API responses; request limits and error contracts; concurrent store access; and concurrent HTTP creates/reads.

From the `field-journal` directory:

```sh
gofmt -w cmd internal
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

The race detector requires CGO and a C compiler. Tests use temporary directories and clean up their journals.

`go build ./...` does not leave binaries in the repository. No runtime journal, export, coverage file, or compiled binary is part of the source tree.
