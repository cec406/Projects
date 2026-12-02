# Release Board

**Deployment readiness and operational handoff for disconnected field sites.**

Release Board is an original, dependency-free Node.js and browser application for coordinating synthetic field releases. It gives a local operations team one register of releases, required evidence, readiness gates, status transitions, handoff notes, and audit activity. It does **not** execute deployments or connect to real infrastructure.

The interface is a responsive, keyboard-accessible operations dashboard. The server is deliberately small: Node's `node:http`, a durable JSON document, and server-sent events. There are no npm dependencies, CDNs, web fonts, frameworks, build tools, or external services.

![Release Board showing three synthetic releases and an evidence checklist](docs/dashboard.webp)

**[Try the browser-only demo](https://grizzlyse.com/release-board/?demo=1)** · [Portfolio case study](https://grizzlyse.com/portfolio/#release-board)

## Quick start

Requirements: **Node.js 22 or newer** (tested with Node 24).

```sh
cd release-board
npm start
```

Or invoke Node directly:

```sh
node server.js
```

Open **http://127.0.0.1:3000**. The server binds to loopback by default and creates an empty data file at `data/release-board.json` on first startup. Runtime data is gitignored.

Useful commands:

```sh
npm start       # start the HTTP server
npm test        # run all node:test suites
npm run check   # syntax-check every JavaScript module
npm run smoke   # start, exercise, gracefully stop, restart, and verify persistence
```

There is no compilation or asset build step. `npm run check` is the static build/sanity check.

### Configuration

Configuration uses environment variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `HOST` | `127.0.0.1` | HTTP listen address. Set `0.0.0.0` only for an intentional trusted-LAN deployment. |
| `PORT` | `3000` | TCP port, from 0 to 65535. Port 0 asks the OS for an ephemeral port. |
| `DATA_FILE` | `data/release-board.json` | JSON persistence path, resolved from the current working directory. |

Example for an isolated field-laptop instance:

```sh
HOST=0.0.0.0 PORT=8080 DATA_FILE=/var/lib/release-board/board.json node server.js
```

That example deliberately exposes the service to the LAN. Read the security limitations below first. `SIGINT` and `SIGTERM` stop new connections, close event streams, drain requests/writes, and exit; a 10-second safety timer forces termination if shutdown stalls.

## Dashboard

The main workspace includes:

- total, ready, preparing, and deployed summary metrics;
- combined text, status, and exact-site filtering;
- release checklist progress and current owner/version/site metadata;
- five required readiness checks with textual evidence and operator attribution;
- explicit blocked reasons before a release can become ready or deployed;
- legal status actions, handoff notes, and per-release activity;
- optimistic-concurrency recovery with a refresh on stale revisions;
- live SSE updates, heartbeats, reconnect/offline indicators, and JSON download;
- a responsive release dialog and mobile layout, visible focus states, semantic forms, screen-reader labels, reduced-motion support, and live status announcements.

The UI constructs dynamic content with `textContent`, `createElement`, and `replaceChildren`; it does not inject untrusted HTML. Press `/` outside a form to focus release search.

## Domain workflow

Every release has a name, site, version, owner, status, per-release revision, timestamps, and these five required checks:

1. **Package staged** — local media/storage reference.
2. **Checksums verified** — trusted manifest/hash verification.
3. **Restore point captured** — backup or snapshot verification.
4. **Operator smoke test** — observed critical workflow result.
5. **Rollback owner assigned** — named responsibility and verification reference.

A check can be completed only with non-empty evidence. Clearing a check also clears its evidence. Evidence is editable only while the release is a draft; reopening a ready release returns it to draft first.

| Current status | Allowed next status | Gate |
| --- | --- | --- |
| `draft` (Preparing) | `ready` | Every required check is complete and has evidence. |
| `ready` (Ready) | `draft` | Reopens the evidence checklist. |
| `ready` | `deployed` | Evidence is revalidated at transition time. |
| `deployed` | `rolled-back` | Records the rollback and optional handoff note. |
| `rolled-back` | `draft` | Starts another readiness attempt. |

Direct draft-to-deployed transitions and other skips are rejected. Evidence is text, not an uploaded file or cryptographic proof; operators remain responsible for the underlying verification.

### Revisions

Each release has an independent optimistic revision beginning at 1. Check and transition mutations require `expectedRevision`, either in the JSON body or as a numeric `If-Match` header (for example, `If-Match: "4"`). A missing revision returns **428**; a stale revision returns **409** with `STALE_REVISION`, the expected value, and the actual value.

The whole board also has a global revision used for SSE invalidation and activity ordering. It increases after each committed mutation.

## HTTP API

All request and response bodies are JSON except SSE and static assets. Mutation requests require `Content-Type: application/json` (optionally with UTF-8 charset) and have a **64 KiB** limit. Errors have this shape:

```json
{
  "error": {
    "code": "READINESS_BLOCKED",
    "message": "All required checks need evidence before this transition.",
    "details": { "reasons": ["Package staged: not completed"] }
  }
}
```

| Method | Route | Description |
| --- | --- | --- |
| `GET` | `/api/health` | Service health, current board revision, and server time. |
| `GET` | `/api/state` | Full UI state: releases/readiness, activity, definitions, statuses, and revisions. |
| `GET` | `/api/releases` | List releases. Optional `query`, `status`, and `site` filters are combined. |
| `POST` | `/api/releases` | Create a draft release. Required: `name`, `site`, `version`, `owner`; optional `actor`. Returns 201. |
| `GET` | `/api/releases/:id` | Retrieve one release with computed readiness. |
| `PATCH` | `/api/releases/:id/checks/:checkId` | Record/clear a check. Body: `complete`, `evidence`, `actor`, `expectedRevision`. `POST` is also accepted. |
| `POST` | `/api/releases/:id/transitions` | Transition status. Body: `status`, `actor`, `note`, `expectedRevision`. |
| `GET` | `/api/events` | SSE `ready` and `change` events, with a comment heartbeat every 15 seconds. |
| `GET` | `/api/export` | Download the raw durable JSON document as an attachment. |

Example create and evidence calls:

```sh
curl -s http://127.0.0.1:3000/api/releases \
  -H 'Content-Type: application/json' \
  -d '{"name":"Relay firmware","site":"North Ridge","version":"4.8.2","owner":"Mara Ellis","actor":"Mara Ellis"}'

curl -s http://127.0.0.1:3000/api/releases/RELEASE_ID/checks/package-staged \
  -X PATCH \
  -H 'Content-Type: application/json' \
  -H 'If-Match: "1"' \
  -d '{"complete":true,"evidence":"USB-RIDGE-04; package staged on local disk","actor":"Mara Ellis"}'
```

Replace `RELEASE_ID` with the ID returned by creation. There is no update-name, delete-release, import, or file-upload endpoint.

## Browser-only demo mode

Open **http://127.0.0.1:3000/?demo=1**. Demo mode also activates automatically for pages hosted under the `/release-board/` path (including `/release-board`); the Node server root remains server mode unless `?demo=1` is supplied.

Demo mode uses the same UI and shared domain module, but the API client is replaced by a browser adapter. It:

- seeds three explicitly synthetic releases at different workflow stages;
- stores all demo changes in `localStorage` under `release-board.demo.v1`;
- never calls the Release Board deployment API;
- synchronizes other tabs with `BroadcastChannel` where available and `storage` events as a fallback;
- supports full JSON export and a confirmed **Reset demo** action.

No application backend is needed for demo behavior. For GitHub Pages project hosting, publish the contents of `public/` at the site root and copy `shared/domain.js` into `shared/domain.js` alongside those assets. For example, the published layout for `https://USER.github.io/release-board/` is:

```text
release-board/                  # GitHub Pages project URL root
  index.html
  app.js
  api.js
  demo.js
  styles.css
  favicon.svg
  shared/
    domain.js
```

Point GitHub Pages at the branch or build artifact containing that layout. The `/release-board/` URL automatically runs the local demo; other static-host paths must use `?demo=1`. The Node server maps `/shared/domain.js` to the source file without copying it. Directly double-clicking `index.html` with `file://` is not supported because browsers restrict module imports from local files. Using `npm start` for the demo is simply a convenient static host; demo mutations remain browser-local.

Demo storage is disposable and per-browser, not a multi-user synchronization service. `localStorage` must be available. Cross-tab writes are last-writer-wins at the whole-document level; per-release revisions still detect normal stale UI operations, but the demo does not provide server-grade transactional isolation.

## Architecture

```text
server.js                 Configuration, startup, signals, graceful shutdown
src/
  http.js                 node:http router, static files, API, SSE, limits/headers
  store.js                Serialized transactions, audit events, atomic JSON writes
shared/
  domain.js               Pure validation, readiness, transitions, filters, revisions
public/
  index.html              Accessible application shell and release dialog
  styles.css              Responsive operations dashboard; system fonts only
  app.js                  Rendering, forms, filters, connection and interaction state
  api.js                  Fetch/SSE server adapter
  demo.js                 localStorage adapter and synthetic seed data
  favicon.svg             Original local icon
scripts/
  check.js                Recursive Node syntax checks
  smoke.js                Real CLI start/stop/restart and persistence smoke test
tests/
  domain.test.js          Domain invariants and transition/concurrency behavior
  store.test.js           Persistence, restart, serialization, stale writes, audit
  api.test.js             API, static serving, security, SSE, export, persistence
  browser.test.js         Minimal-DOM selection and static deployment regressions
  durability.test.js      Injected directory-sync failure after commit
  helpers.js              Synthetic fixtures and isolated test directories
```

The server and demo both import `shared/domain.js`. Static serving exposes only `public/` and JavaScript modules under `shared/`; project configuration, tests, server source, and data are not public assets.

### Persistence and consistency

- The entire document is schema-validated on startup and before every commit.
- Mutations execute through one in-process promise queue.
- A transaction clones current state, applies domain rules, appends audit activity, and increments revisions.
- The candidate document is written to a unique same-directory temporary file with mode `0600`, flushed with file `fsync`, and atomically renamed over the destination.
- Rename is the commit point. After it succeeds, the containing directory is `fsync`ed to strengthen crash durability.
- If directory open, `fsync`, or close fails after rename (including on platforms where it is unsupported), the transaction remains committed: the server logs a durability warning, publishes the new in-memory state, notifies SSE subscribers, and returns success. The rename is visible, but survival across a sudden power loss is uncertain.
- Failures before rename leave the committed memory and destination file unchanged; the queue accepts later transactions. A crash between rename and publishing memory is recovered by reading the committed file on restart.
- The latest **500** activity entries are retained. Release records are not automatically pruned.

This is durable local persistence, not a distributed database. Use a local disk rather than assuming network-filesystem rename/fsync semantics.

### HTTP hardening

Responses include a restrictive Content Security Policy, `nosniff`, denied framing, no-referrer policy, same-origin resource policy, and a restrictive permissions policy. API responses are `no-store`; static files require revalidation. The router constrains methods, JSON media type and body size, static path traversal, exposed file types, request/header timeouts, and requests per connection. CORS is not enabled.

## Tests and verification

```sh
node --test
node scripts/check.js
node scripts/smoke.js
```

The `node:test` suite covers domain validation, required evidence, readiness reasons, legal/illegal transitions, evidence locking, stale/missing revisions, filters, state validation, atomic file behavior, clean restart, queue recovery, competing writers, global revisions, audit activity, API creation/list/detail/check/transition/export, JSON and media-type failures, request size limits, static/HEAD serving, path privacy, method constraints, security headers, health, and SSE ready/heartbeat/change events.

Tests create isolated data only under `.test-tmp/` inside the project and remove it afterward. They do not need npm packages, network access beyond loopback, real deployment infrastructure, or a browser automation binary. A minimal DOM harness imports the actual dashboard and demo modules to test release-card selection and static deployment paths; it is not a full browser or cross-browser visual test. A fault-injection test verifies the post-rename durability-warning path and subsequent writes.

## Security and operational limitations

**Release Board is designed for a trusted field LAN or a single operator machine. It has no authentication, authorization, user accounts, CSRF tokens, TLS, rate limiting, or audit non-repudiation.** Anyone who can reach the server can read and change the board. The actor name is self-declared audit metadata, not identity proof. Keep the default loopback binding, or place an intentional deployment behind appropriate network controls and an authenticated TLS reverse proxy.

Other important limits:

- It coordinates synthetic readiness records; it does not run deployments, verify checksums itself, manage secrets, or store binary evidence.
- One Node process owns the JSON file. Do not run multiple writers against the same file.
- Whole-document JSON writes are appropriate for a small field register, not high-volume or large-team telemetry.
- SSE refreshes connected clients but is not an offline message queue. A disconnected client should reload state after reconnecting.
- Export is a backup/interchange snapshot, not a cryptographically signed artifact; import/restore tooling is not included.
- Demo localStorage is not shared between browsers or devices and can be cleared by the browser or operator.
- Activity is an editable-file audit trail, capped at 500 entries, not tamper-evident compliance logging.
- No automatic backups, retention policy, schema migrations, real-time presence, or conflict merge UI are provided.

For field use, keep the data file on reliable local storage, include it in an appropriate backup process, restrict network access, and treat exported evidence as operational data.
