# Field Relay — offline-first field telemetry

A working **store-and-forward telemetry prototype** for an intermittently connected field site. Simulated vehicle, robot and sensor nodes use separate durable local queues, run by one fleet-simulator process. When simulated delivery resumes, the nodes retry queued events; the hub records each event ID once and distinguishes a replay from a conflicting event.

This is a **synthetic demonstration**: it does not connect to real robots, aircraft, sensors, radios or SATCOM, measure real bandwidth, issue commands, or autonomously control equipment. A real deployment would need integration, safety, access-control and network testing for its actual hardware and environment.

## Why build it?

A deployment may have local compute when its upstream connection is unreliable. A live dashboard alone cannot recover telemetry generated while disconnected. This project exercises the operator-facing workflow: accept that connectivity may fail, keep a local queue, reconnect, retry without creating duplicate records, and expose the observations and their observed/received timestamps.

```text
 SIMULATED FIELD NODES                         PRIVATE HUB
 vehicle  ──> local durable queue ──┐
 robot    ──> local durable queue ──┼── intermittent link ──> validate + persist
 sensor   ──> local durable queue ──┘                           │
                               ACK only after commit            ├─ bounded API
                                                                └─ operator view
```

The link scheduler in the simulator is artificial; it skips delivery during a configured interval rather than changing a real interface. The separate rehearsal stops the loopback hub to test an actual failed TCP connection and recovery.

## Components

- `hub.py` — authenticated HTTP ingestion, duplicate/conflict handling, persistent SQLite store and bounded read endpoints.
- `edge.py` — locally persisted per-node sequence and queue, synthetic data generation, a bounded JSON-stdin capture interface for an operator-built adapter, and acknowledged retries. No real device adapter is included.
- `simulate.py` — three synthetic nodes with repeatable simulated online/offline periods. Runs until stopped and caps each local pending queue; it never manipulates a real radio or network interface.
- `static/` — self-contained operator interface with a local coordinate plot, asset roster and event ledger. No external map service or CDN.
- `rehearsal.py` — self-contained loopback experiment: deliver, stop the hub, queue observations, reopen the edge databases, restart the hub and test a duplicate retry after a deliberately unrecorded acknowledgement. Uses temporary data only.
- `test_hub.py`, `test_edge.py` — regression tests for validation, persistence and failure handling.

## Data and security boundaries

A unique event ID identifies a retry. The hub persists a new event before returning success; replaying the same canonical event ID and contents returns a duplicate acknowledgement, while a reused ID with changed content is a conflict. This is **idempotent hub storage for one event ID**, not proof that an upstream physical sensor emitted exactly one observation. Device clocks can be wrong, events can arrive out of order, and sequence numbers are not a globally unique ordering mechanism.

The hub requires a shared bearer token for data APIs; a user who can read with that token can also write. The web UI keeps the token in browser memory, not durable browser storage. The hub itself has **no TLS, no per-device identities, no command authorization and no multi-tenant isolation**. Restrict access to an authenticated private transport such as a correctly configured Tailnet, or use a hardened authenticated TLS proxy. Protect token files and SQLite data with OS permissions. Never put real sensitive telemetry, passwords or tokens into public repositories or logs. HTTP Host checks are not authentication.

The implementation is a prototype, not safety-critical or production-ready software. It does not validate real-world coordinates, authenticate a device's identity, secure a compromised endpoint, certify a radio network, or ensure delivery after disk failure. Review [operations](docs/operations.md) before running it. All inputs to the edge CLI, including the hub URL and token file, are operator trusted.

## Verified lab demonstration

On 2026-12-01, the Linux host ran **55 Python tests** and **8 browser-logic fixtures** successfully. A temporary loopback rehearsal stopped the hub, retained 27 queued observations across reopening three edge databases, then recovered with 36 unique events stored after a deliberately repeated event. This is a synthetic local experiment; it is not a field link, throughput benchmark, or off-host durability test.

The private lab runs the hub and a separate simulator container. During one observed cycle, each of the three synthetic queues grew to two observations while delivery was intentionally paused; each then delivered three and returned to zero. The hub is bound to the host's Tailscale IP, while token-protected endpoints require a shared credential. The Tailscale boundary does not supply per-user app permissions. See [operations](docs/operations.md) for access and resource limits.

## Run the tests and rehearsal

Requires Python 3.12+ and the standard library:

```sh
python3 -m unittest discover -v
python3 rehearsal.py
```

The rehearsal uses temporary local files, synthetic data and an isolated loopback listener. It does not connect to or change a running lab. Its output is a report of the checks performed in that particular run, not a claim about real networks or devices.

## Further reading

- [Architecture and delivery semantics](docs/architecture.md)
- [Operating the private lab and simulated fleet](docs/operations.md)
- [Security, known limitations and next steps](docs/security.md)
