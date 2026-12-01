"""Run a self-contained, synthetic connectivity-loss and replay rehearsal.

This uses temporary local databases and a loopback hub. It never touches the
running deployment, real devices, external links or production telemetry.
"""
from __future__ import annotations

from contextlib import closing
import argparse
import http.client
import json
from pathlib import Path
import sqlite3
import tempfile
import threading
import time

import edge
import hub


ASSETS = ("sim-vehicle-1", "sim-robot-1", "sim-sensor-1")
TOKEN = "local-rehearsal-only-token-0123456789"


def require(condition, message):
    if not condition:
        raise RuntimeError("Rehearsal check failed: " + message)


def start_hub(directory: Path, port: int):
    server = hub.create_server("127.0.0.1", port, str(directory / "hub.db"),
                               str(directory / "token"), "127.0.0.1")
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, thread


def stop_hub(server, thread):
    server.shutdown()
    server.server_close()
    thread.join(timeout=5)
    if thread.is_alive():
        raise RuntimeError("Test hub did not stop")


def run() -> dict:
    started = time.monotonic()
    with tempfile.TemporaryDirectory(prefix="field-relay-exercise-") as temporary:
        directory = Path(temporary)
        token_path = directory / "token"
        token_path.write_text(TOKEN, encoding="ascii")
        token_path.chmod(0o600)
        queues = []
        server = None
        thread = None
        try:
            server, thread = start_hub(directory, 0)
            port = server.server_port
            origin = f"http://127.0.0.1:{port}"
            for asset in ASSETS:
                connection = edge.open_queue(directory / (asset + ".db"))
                queues.append((asset, connection))
                edge.generate(connection, asset, 3)
                acknowledged, ok = edge.flush(connection, origin, TOKEN, limit=3, timeout=1)
                require(ok and acknowledged == 3 and edge.pending_count(connection) == 0, "initial delivery")

            # Stop the receiver entirely; a real loopback connection attempt must
            # fail and leave data in each independently durable edge queue.
            stop_hub(server, thread)
            server = thread = None
            for asset, connection in queues:
                edge.generate(connection, asset, 9)
                acknowledged, ok = edge.flush(connection, origin, TOKEN, limit=9, timeout=1)
                require(not ok and acknowledged == 0 and edge.pending_count(connection) == 9, "offline queue retained")
                connection.close()
            queues.clear()

            # Reopen every edge DB to demonstrate the queue survives restart.
            for asset in ASSETS:
                connection = edge.open_queue(directory / (asset + ".db"))
                queues.append((asset, connection))
                require(edge.pending_count(connection) == 9, "queue survived reopen")
            server, thread = start_hub(directory, port)

            # Model a lost ACK: deliver the first queued event, deliberately do
            # not remove it locally, then let flush resend it. The hub must
            # acknowledge the replay without creating another stored event.
            _, first = queues[0]
            event_id, payload = first.execute("SELECT event_id, payload FROM queue ORDER BY id LIMIT 1").fetchone()
            require(edge.post_event(edge.hub_origin(origin), TOKEN, payload, event_id, 1), "first delivery")
            with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=2)) as client:
                client.request("POST", "/api/v1/observations", payload,
                               {"Content-Type": "application/json", "Authorization": "Bearer " + TOKEN})
                response = client.getresponse()
                reply = json.loads(response.read())
                require(response.status == 200 and reply == {"status": "duplicate", "event_id": event_id}, "duplicate acknowledgement")
            for _, connection in queues:
                acknowledged, ok = edge.flush(connection, origin, TOKEN, limit=9, timeout=2)
                require(ok and acknowledged == 9 and edge.pending_count(connection) == 0, "catch-up delivery")
            with closing(sqlite3.connect(directory / "hub.db")) as conn:
                total = conn.execute("SELECT COUNT(*) FROM observations").fetchone()[0]
                per_asset = dict(conn.execute("SELECT asset_id, COUNT(*) FROM observations GROUP BY asset_id"))
            require(total == 36 and per_asset == {asset: 12 for asset in ASSETS}, "unique stored event counts")
            return {"scenario": "synthetic_loopback_outage_and_lost_ack",
                    "assets": len(ASSETS), "events_generated": 36,
                    "delivered_before_outage": 9, "queued_during_outage": 27,
                    "pending_after_edge_restart": 27, "pending_after_recovery": 0,
                    "lost_ack_replay": "duplicate_acknowledged_once",
                    "unique_events_stored": total,
                    "per_asset": per_asset,
                    "elapsed_seconds": round(time.monotonic() - started, 3)}
        finally:
            for _, connection in queues:
                connection.close()
            if server is not None and thread is not None:
                stop_hub(server, thread)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.parse_args()
    print(json.dumps(run(), indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
