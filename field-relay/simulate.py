"""Bounded synthetic edge fleet. This does not control real assets or a real link."""
from __future__ import annotations

import os
from pathlib import Path
import signal
import sys
import time

import edge

# Each node owns a durable queue; measurements and outage schedule are synthetic.
ASSETS = ("sim-vehicle-1", "sim-robot-1", "sim-sensor-1")


def setting(name: str, default: int, minimum: int, maximum: int) -> int:
    value = int(os.environ.get(name, str(default)))
    if not minimum <= value <= maximum:
        raise ValueError("Invalid simulation setting: " + name)
    return value


def main() -> int:
    try:
        interval = setting("FIELD_RELAY_SIM_INTERVAL", 10, 1, 300)
        offline = setting("FIELD_RELAY_SIM_OFFLINE_TICKS", 3, 1, 100)
        online = setting("FIELD_RELAY_SIM_ONLINE_TICKS", 6, 1, 100)
        max_pending = setting("FIELD_RELAY_SIM_MAX_PENDING", 1000, 3, 100000)
        directory = Path(os.environ.get("FIELD_RELAY_SIM_DIR", "/data"))
        origin = os.environ["FIELD_RELAY_HUB"]
        edge.hub_origin(origin)
        token = edge.read_token(os.environ["FIELD_RELAY_TOKEN_FILE"])
        if not directory.is_dir():
            raise ValueError("Simulation directory does not exist")
        connections = []
        try:
            for asset in ASSETS:
                connections.append((asset, edge.open_queue(directory / (asset + ".db"))))
        except BaseException:
            for _, conn in connections:
                conn.close()
            raise
    except (ValueError, OSError, KeyError) as exc:
        print("Simulation failed to start; check settings and private files.", file=sys.stderr, flush=True)
        return 1

    running = True

    def stop(_signum, _frame):
        nonlocal running
        running = False

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    tick = 0
    try:
        while running:
            # Simulated outage is a scheduling decision: no actual network
            # interface or firewall is modified by this process.
            link_up = tick % (offline + online) >= offline
            for asset, conn in connections:
                generated = edge.pending_count(conn) < max_pending
                if generated:
                    edge.generate(conn, asset, 1)
                delivered = 0
                delivery = "scheduled_offline"
                if link_up:
                    delivered, ok = edge.flush(conn, origin, token, limit=100, timeout=2.0)
                    delivery = "attempted" if ok else "unacknowledged"
                print(f"synthetic asset={asset} generated={int(generated)} delivery={delivery} "
                      f"acknowledged={delivered} pending={edge.pending_count(conn)}", flush=True)
            tick += 1
            # Wake promptly for a graceful shutdown without busy waiting.
            end = time.monotonic() + interval
            while running:
                remaining = end - time.monotonic()
                if remaining <= 0:
                    break
                time.sleep(min(0.25, remaining))
    except (ValueError, OSError) as exc:
        print("Simulation stopped; queued data remains on disk.", file=sys.stderr, flush=True)
        return 1
    finally:
        for _, conn in connections:
            conn.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
