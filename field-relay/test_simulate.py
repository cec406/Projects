"""Exercise the actual simulator process against a private temporary hub."""
from __future__ import annotations

from contextlib import closing
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import threading
import unittest

import hub


class SimulatorProcessTests(unittest.TestCase):
    def test_fleet_queues_then_forwards(self):
        with tempfile.TemporaryDirectory(prefix="field-relay-sim-test-") as tmp:
            root = Path(tmp)
            token = root / "token"
            token.write_text("a-private-test-token-for-local-use-12345\n", encoding="ascii")
            token.chmod(0o600)
            server = hub.create_server("127.0.0.1", 0, str(root / "hub.db"), str(token), "127.0.0.1")
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            environment = dict(os.environ, FIELD_RELAY_SIM_DIR=str(root),
                               FIELD_RELAY_HUB=f"http://127.0.0.1:{server.server_port}",
                               FIELD_RELAY_TOKEN_FILE=str(token), FIELD_RELAY_SIM_INTERVAL="1",
                               FIELD_RELAY_SIM_OFFLINE_TICKS="1", FIELD_RELAY_SIM_ONLINE_TICKS="1")
            proc = None
            try:
                proc = subprocess.Popen([sys.executable, "-u", "simulate.py"],
                                        cwd=Path(__file__).resolve().parent, env=environment,
                                        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                        text=True, encoding="utf-8")
                lines = []
                delivered = threading.Event()

                def collect():
                    for line in proc.stdout:
                        lines.append(line)
                        if "asset=sim-sensor-1" in line and "delivery=attempted" in line:
                            delivered.set()

                reader = threading.Thread(target=collect, daemon=True)
                reader.start()
                self.assertTrue(delivered.wait(12), "simulated fleet did not forward after its offline phase")
                proc.terminate()
                proc.wait(timeout=10)
                reader.join(timeout=5)
                proc.stdout.close()
                self.assertTrue(any("delivery=scheduled_offline" in line and "pending=1" in line for line in lines))
                self.assertTrue(any("delivery=attempted" in line and "acknowledged=2" in line for line in lines))
                with closing(sqlite3.connect(root / "hub.db")) as conn:
                    self.assertEqual(conn.execute("SELECT COUNT(DISTINCT asset_id) FROM observations").fetchone()[0], 3)
                    self.assertEqual(conn.execute("SELECT COUNT(*) FROM observations").fetchone()[0], 6)
            finally:
                if proc is not None and proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                if proc is not None and proc.stdout and not proc.stdout.closed:
                    proc.stdout.close()
                server.shutdown()
                server.server_close()
                thread.join(timeout=5)


if __name__ == "__main__":
    unittest.main()
