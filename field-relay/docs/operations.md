# Operations and repeatable checks

The service and demo fleet are separate processes. The provided simulation generates synthetic measurements, and its scheduled link outage is a software decision; it does not turn off a real network or emulate SATCOM performance. Never use the simulator as evidence of actual platform or radio integration.

## Lab host deployment

The host runs the hub and fleet as separate non-root containers, bound to the Tailscale interface on TCP `18081`, with a dedicated token and persistent directories under `~/field-relay/`. From an authorized Tailnet device, open `http://<lab-host>:18081/` and enter the token. To display it privately in your own SSH terminal, run `cat ~/field-relay/token` on the host; do not paste it into an issue, message or public screenshot. The application itself has no HTTPS; Tailnet provides transport encryption only for traffic routed through it. Review Tailnet ACLs; any token holder can read and write.

The demo uses three queues and a 20-second tick. Two ticks intentionally skip sending, then four allow sends; these are **scheduled synthetic phases**, not detection or emulation of a real RF connection. The edge keeps unacknowledged events and reports delivery failures. The hub allows up to 300,000 stored events and 100 asset IDs. The simulator stops generating new samples per queue at 1,000 pending; no sample is created during a capped tick. This bounded demo is not indefinite unattended telemetry collection and has no automatic retention or backup. At three events per 20 seconds, 300,000 events is approximately 23 days under continuous ideal conditions; monitor it and plan retention before the cap is reached.

```sh
docker ps --filter name=field-relay
docker logs --tail 30 field-relay-simulator
docker stop field-relay-simulator field-relay-hub  # stop without deleting stored data
# After a stop, start the hub and then the simulator:
docker start field-relay-hub
docker start field-relay-simulator
```

`deploy/start-tailnet-demo.sh` documents the initial container creation. It refuses to replace existing containers and uses host networking with a listener bound to the Tailnet IP; host networking is not an egress isolation boundary. The token and SQLite state remain on the server and out of Git. If the Tailnet IP changes, review the script and recreate the containers with the new listener and allowlist. A restart alone keeps their old environment.

## Start a hub locally

Use Python 3.12+ and an operator-owned private directory. Generate a strong token **on the machine where it will be stored**, never in source control. On Linux:

```sh
umask 077
mkdir -p private
python3 -c 'import secrets; print(secrets.token_urlsafe(48))' > private/token
export FIELD_RELAY_TOKEN_FILE="$PWD/private/token"
export FIELD_RELAY_DB="$PWD/private/hub.db"
python3 hub.py
```

By default the service listens on `127.0.0.1:18081`. `/healthz` is unauthenticated liveness, not a dependency or data-integrity check. Use an SSH tunnel or a reviewed private network configuration; do not expose the HTTP service publicly. The built-in application does not provide TLS or separate read/write authorization. On Windows, use file ACLs instead of assuming POSIX modes are enforced.

## Enqueue and forward synthetic events

```sh
export FIELD_RELAY_HUB=http://127.0.0.1:18081
export FIELD_RELAY_TOKEN_FILE="$PWD/private/token"
python3 edge.py --db private/vehicle.db --asset-id sim-vehicle-1 generate --count 12
python3 edge.py --db private/vehicle.db status
python3 edge.py --db private/vehicle.db flush --limit 100
```

Use a separate edge database per node and a different file for the hub. If the hub is unavailable, unacknowledged events remain queued. An operator can also pipe one bounded JSON observation to `capture`; it is a generic input interface, not a real device adapter:

```sh
printf '%s\n' '{"kind":"sensor","data":{"temperature_c":21.5}}' | \
  python3 edge.py --db private/vehicle.db --asset-id sim-vehicle-1 capture
```

See `python3 edge.py --help` for bounds and configuration. Hub origins are operator-trusted; never send a real token to an untrusted server. Keep the `.flush.lock` file alongside its queue while any edge process is running; it coordinates uploaders and must not be deleted while in use.

## Verify the failure workflow safely

```sh
python3 -m unittest discover -v
python3 rehearsal.py
```

The rehearsal creates a temporary hub and three queues on loopback, sends initial observations, **stops the hub**, verifies that delivery fails and the queue persists across database reopen, restarts the hub, and tests retry after deliberately not recording an acknowledgement. It asserts the expected unique event count and removes its temporary data at the end. It doesn't modify the live hub, firewall or cluster. Output describes one synthetic test run.

## Operational safety

Protect the private token and database directories, including backups and SQLite WAL/journal files. The shared token permits both viewing and ingest, and the UI doesn't store it in browser storage. Rotate it by generating a new secret and restarting all participating processes during a controlled interval. The hub limits event and asset counts (`FIELD_RELAY_MAX_EVENTS` and `FIELD_RELAY_MAX_ASSETS`); when full it returns HTTP 507 for new data but still recognizes duplicate retries. It does not auto-delete records. The simulator caps pending items per queue and stops generating new samples when full; check logs and queue depth rather than assuming data was captured. Check disk usage and do not assume one server's disks are backed up. The server is a prototype, not an incident command or real asset-control system.
