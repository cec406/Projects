# Security and limitations

## Trust boundaries

The operator provisions a private bearer token, chooses the hub destination, and controls the edge and hub hosts. A token holder can read **and write** telemetry; there are no device-specific credentials, roles, rotation service, revocation list or tenant isolation. The configured endpoint sees the token. Never use an untrusted hub or put secrets in URLs.

The application provides HTTP, not TLS. Restrict the listener to a known private interface and authorize devices at the network layer; Tailnet encryption protects traffic on that path, but it is not application-level user authorization. For use outside that boundary, put a reviewed, authenticated TLS service in front and validate the entire access path. Do not expose this demo directly to the public internet.

## Data and resilience

The shipped producers generate synthetic observations; the hub does not prove that received events are synthetic or that a sender is a real device. Field observations may reveal sensitive location or operational details. Treat databases and backups as private, including SQLite WAL files. Do not publish tokens, real data, topology, screenshots with real coordinates, or raw database dumps.

The queue is persistent but remains vulnerable to loss or corruption of its host storage. Backups and independent restore tests remain necessary. Replays are deduplicated by event ID and payload, not by sensor intent. The hub rejects new events when its configured event or asset quota is reached; it does not delete old observations automatically. Producers must handle `507` by keeping events queued. The simulator eventually stops generating new samples when its queue cap is reached; it does not claim to have captured those missing measurements. Shared credentials and application-side quotas are not a substitute for network rate limiting, observability, or device attestation. Timestamps are supplied by the producer; clock skew can make calculated lag misleading or negative.

## Hardening before real deployment

- Device-specific identity and mutually authenticated TLS; role-based read/write access and credential rotation.
- Rate limits and resource monitoring, backup/restore exercises, and an explicit data retention policy.
- Threat-model actual adapters, inputs, sensitive coordinates and disconnect behavior; restrict network egress.
- Place collectors and hub on separate hardware and exercise restart, clock skew, packet loss and prolonged storage pressure.
- Add real observability, incident response and independent security review. Do not connect actuators or autonomous controls without a separate safety architecture.
