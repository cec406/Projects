# Architecture and delivery semantics

## Mission and scope

Field Relay models a field site whose upstream link to a hub may go away. Three **synthetic** producer queues represent different asset classes; the provided fleet simulator runs them in one process and they do not control physical equipment. The UI is useful to an operator because it shows what was recorded and when the hub received it, including delayed observations after a simulated outage.

## Event path

1. An edge node creates an event with a UUID, asset ID, type, observed timestamp, local sequence number and bounded scalar data. It commits that event to a local SQLite queue before any send attempt.
2. The edge uploader sends queued events in order to a configured, trusted hub. A network error or unverified acknowledgement leaves the event queued.
3. The hub validates the event and stores it in SQLite in a transaction. The hub acknowledges after the transaction commits.
4. If an acknowledgement is lost and the edge retries, the hub recognizes the same event ID and canonical payload and returns `duplicate` without inserting a second record. The same ID with different content is rejected as a conflict.
5. The browser retrieves authenticated asset summaries and recent observations. Lag is the difference between event and receipt timestamps; it is useful only if producer clocks are trustworthy.

This design aims for at-least-once transport with an idempotent hub insert per event ID. It is not end-to-end exactly-once generation, durable replication, an immutable audit log, or a guarantee against disk loss. The edge's persisted sequence is local to its queue; its uniqueness is not enforced globally.

## Current implementation boundaries

- Python standard library; SQLite for persistent state. One host is still a single failure domain. A queue and hub on the same host model disconnection in software, not physical site isolation.
- HTTP APIs use a shared bearer token and must be protected by a trusted transport and network access policy. Readers holding the shared token can also submit data.
- The hub does not initiate connections to the edge. The user-provided hub origin is trusted by the edge and must not be changed by untrusted users.
- Simulation uses an explicit scheduled online/offline state. It does not emulate SATCOM physics, packet loss, a network QoS policy or live RF equipment.
- `rehearsal.py` separately exercises real local socket failure by stopping a temporary hub. A deliberately unrecorded acknowledgement exercises replay handling; it is not a benchmark of a real field connection.

## Evidence and future work

A useful future demonstration would run the edge on a separate device and test controlled packet loss and latency, clock skew, database recovery, per-device credential rotation and independent backup/restore. An adapter for an actual authorized system would need its own data contract, operator review, rate limits, privacy analysis, authenticated TLS and safety case. None are implied by the synthetic demo.
