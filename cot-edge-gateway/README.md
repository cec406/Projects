# CoT Edge Gateway

**A synthetic defensive/integration lab for disconnected edge telemetry.** CoT Edge Gateway accepts a deliberately limited Cursor-on-Target (CoT) XML event/point subset over TCP or UDP, normalizes it, journals it locally, and forwards JSON to a configurable HTTP upstream when connectivity returns. A REST API, real protobuf/gRPC API, and embedded dashboard expose queue and event state. The demo inputs, coordinates, and upstream are synthetic. This is not a weapon system, a customer integration, an ATAK plugin, or a certified ATAK, Lattice, or Palantir product. No vendor affiliation or interoperability certification is implied.

The engineering problem: an edge integration should remain observable and preserve bounded work when its upstream is offline. This project demonstrates transport framing, input validation, durable state transitions, operational diagnostics, recovery, and tradeoffs—not operational deployment readiness.

```
Synthetic CoT client -- TCP stream / UDP datagram --> parser + validator
                                                        |
                                                  fsync JSONL journal
                                                        |
                                REST + gRPC <--- retained events / queue
                                                        |
                                  retry/backoff --> HTTP JSON upstream
```

## Quick start

Requires Go 1.23 or newer. From the repository root, use three terminals:

```sh
go run ./cmd/cot-gateway mock-upstream
go run ./cmd/cot-gateway serve --config examples/config.synthetic.json
go run ./cmd/cot-gateway send-pli --count 3
```

Open **http://127.0.0.1:8080/**. The mock receives JSON at `POST /v1/events`; inspect `http://127.0.0.1:9091/v1/received`. Send UDP using `go run ./cmd/cot-gateway send-pli --proto udp --target 127.0.0.1:10001`. Stop and restart the mock to see pending events and retries; `curl -X POST -H 'X-Cot-Edge-Request: drain' http://127.0.0.1:8080/v1/queue/drain` requests an immediate retry. Stop the gateway with Ctrl-C. Default persistent data is `./data/journal.jsonl` (ignored by Git). For an isolated run, pass `--data-dir /tmp/cot-demo`. `serve --help` shows other overrides. If running without a mock, pass `--disable-upstream` to retain events locally; the finite queue eventually fills.

## APIs

| Endpoint | Meaning |
|---|---|
| `GET /healthz` | Process liveness |
| `GET /readyz` | 503 on full queue, journal failure, or terminal server failure; upstream failures report degraded but remain ready |
| `GET /v1/metrics` | Queue, ingest and forwarder diagnostics |
| `GET /v1/events?limit=50&state=pending&uid=SYNTH-1` | Newest retained events, optional filters |
| `GET /v1/events/{id}` | One retained event |
| `GET /v1/export` | Retained events as newline-delimited JSON, oldest first |
| `POST /v1/queue/drain` | Wake forwarder immediately; never clears the queue; requires `X-Cot-Edge-Request: drain` |

Examples:

```sh
curl -s http://127.0.0.1:8080/v1/metrics
curl -s 'http://127.0.0.1:8080/v1/events?limit=10'
curl -s http://127.0.0.1:8080/v1/export
```

The real gRPC service is `cotedge.v1.Gateway` at `127.0.0.1:9090`, with `ListEvents`, `GetEvent`, server-streaming `WatchEvents`, and `GetHealth`. It uses the checked-in `.proto`; server reflection is not enabled. With `grpcurl` installed:

```sh
grpcurl -plaintext -import-path proto -proto cotedge/v1/gateway.proto \
  -d '{"limit":10}' 127.0.0.1:9090 cotedge.v1.Gateway/ListEvents
grpcurl -plaintext -import-path proto -proto cotedge/v1/gateway.proto \
  -d '{}' 127.0.0.1:9090 cotedge.v1.Gateway/GetHealth
```

Live watches atomically subscribe and take a snapshot, then use a bounded buffer; a slow client can miss updates. Query retained events to reconcile. gRPC health reports journal and terminal-server errors. Neither API is authenticated or encrypted; use only in an isolated trusted lab. REST requests require the exact configured HTTP Host and port (for port 0, the selected port); browser drain requests additionally require the non-simple header above and, when present, an Origin exactly matching `http://<configured-host>:<port>`. The dashboard supplies that header. There is no CORS allowance. This is a browser-origin mitigation, not authentication; direct clients can supply the header, and TLS/reverse-proxy deployments are not supported.

## Data, framing, and delivery semantics

Each normalized JSON event contains `id`, `uid`, `type`, UTC `time`, `start`, `stale`, WGS84 `latitude`/`longitude` (degrees), `hae` (metres), `received_at`, source `protocol` and `peer`, and local delivery `state`. ID is SHA-256 over UID, type and canonical UTC event time separated by NUL bytes. Within the retained window the same identity and payload is a duplicate; different position or start/stale is a conflict, and the original stays unchanged. Source and receipt time do not affect duplicate comparison. Once a delivered event ages out of retention, its ID is no longer remembered.

The subset requires `<event>` with UID, type and RFC3339 time/start/stale, plus one `<point>` with finite lat/lon/hae. Start must be at or before time and stale after time. Latitude is [-90,90], longitude [-180,180], HAE [-12000,100000] metres. UID and type are restricted to safe ASCII characters, 1–128 bytes. Unknown detail is ignored. This is not a full CoT schema implementation, ATAK wire compatibility guarantee, freshness policy, or geographic validity check. TCP accepts adjacent/fragmented XML events without length prefixes, bounded per frame; malformed streams close. In addition to the idle timeout, `tcp.frame_timeout` limits the total time to finish a frame. The current framer reparses the accumulated buffer on each read, so highly fragmented frames can consume quadratic CPU within the configured size/time/connection limits; it is not suitable for hostile traffic. UDP accepts one XML event per datagram; UDP can drop, reorder, truncate, or duplicate. No ingress acknowledgement is sent by either transport, so send success is **not** proof of durable acceptance. Invalid/full/conflict cases appear in diagnostics.

A successful local enqueue appends a JSONL event record and calls `fsync` before exposing it; a successful upstream 2xx is followed by an fsynced acknowledgement record. Startup replays the journal and refuses incomplete/corrupt records. Journal snapshots compact at startup and periodically thereafter with a temporary file, rename, and directory sync; delivered entries are bounded by `recent_capacity`, and pending entries by `queue_capacity`. Historical replay tolerates transient capacity excess until later acknowledgements, then applies the new capacity; startup fails if the final pending set exceeds capacity. The journal is read into memory during replay, so pre-existing abnormally large or externally modified journals are not a hard-bounded input. A write, sync, or compaction failure poisons the live store: subsequent enqueue/ack operations fail, readiness reports storage failure, and operators must investigate and reopen; an incomplete tail is not silently repaired. On full, new unique input is rejected; existing exact duplicates remain recognizable. The gateway retries the oldest pending event with exponential backoff and a configured request timeout; redirects are not followed and all non-2xx responses remain pending. A single failing event can block later events. The upstream receives `Idempotency-Key: <event ID>` but may ignore it. A crash or lost response between remote acceptance and local acknowledgement causes **at-least-once** redelivery, not exactly-once delivery. `delivered` means an HTTP 2xx and local acknowledgement, not downstream processing or durable remote storage. Storage guarantees depend on the host filesystem and hardware honoring fsync; the journal is single-process only, and an I/O failure can leave an ambiguous or corrupt tail requiring operator investigation. Keep external backups; do not manually edit a live journal.

Counters are process-local and reset after restart; queue gauges reflect replayed state. The queue, retention, frame sizes, connection count and retry timings are configurable in `examples/config.synthetic.json`. HTTP read/write/idle timeouts and graceful shutdown are configured. All listeners default to loopback. TCP, UDP and gRPC can be disabled independently in the JSON file.

## Security and scope

This is a local, synthetic integration demonstration. There is no TLS, authentication, authorization, secrets management, multi-process journal lock, audit trail, schema registry, or untrusted-network hardening. The upstream URL and peer data must be trusted. Do not expose the dashboard, drain endpoint, or ingest ports to a public network. No claims are made about ATAK, Lattice, Palantir, or any customer system's certification or product integration.

## Reproducibility and checks

```sh
gofmt -w cmd internal
go test ./...
CGO_ENABLED=1 go test -race ./...   # requires a C toolchain
go vet ./...
go build ./...
go test ./internal/app -run '^TestLoopback$' -count=1 -v
go test ./internal/cot -run '^$' -bench BenchmarkParse -benchmem -count=1
```

`reports/smoke.json` records a real local TCP/UDP/REST/gRPC loopback integration test. `reports/benchmark.json` records a single-process XML parse/normalize microbenchmark, **not** network throughput, disk throughput, or a production SLA. Results are environment-specific. Outage/recovery is exercised by the forwarder test. Regenerate both reports from actual test output with `python3 reports/generate.py --go /path/to/go`; the script fails rather than reporting a passing run if a command fails. The project was verified using the Go toolchain version recorded in the reports; the module and pinned dependencies target Go 1.23.

### Regenerate protobuf

The checked-in output was generated with `protoc 25.5`, `protoc-gen-go v1.35.2`, and `protoc-gen-go-grpc v1.5.1`. Install those versions separately, ensure their executables are on `PATH`, then run:

```sh
mkdir -p internal/gen
protoc -I proto --go_out=paths=source_relative:internal/gen \
  --go-grpc_out=paths=source_relative:internal/gen proto/cotedge/v1/gateway.proto
```

The standard protobuf includes bundled with protoc are needed for `google/protobuf/timestamp.proto`. Generated code is checked in; protoc is not needed for builds.
