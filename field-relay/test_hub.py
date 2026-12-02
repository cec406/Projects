import base64
import concurrent.futures
from contextlib import closing
import hashlib
from datetime import datetime
import http.client
import json
import os
from pathlib import Path
import select
import socket
import sqlite3
import tempfile
import threading
import time
import unittest
from uuid import uuid4
from unittest.mock import patch

import hub

TOKEN = "test-token-" + "x" * 40


def observation(**changes):
    event = {
        "event_id": str(uuid4()),
        "asset_id": "rover-1",
        "kind": "position",
        "observed_at": "2026-01-01T12:00:00Z",
        "sequence": 1,
        "data": {"latitude": 1.5, "note": "simulated"},
    }
    event.update(changes)
    return event


class HubHTTPTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.db = self.directory / "hub.db"
        self.token_file = self.directory / "token"
        self.token_file.write_text(TOKEN + "\n", encoding="ascii")
        if os.name == "posix":
            self.token_file.chmod(0o600)
        self.server = None
        self.thread = None
        self.start()
        self.addCleanup(self.stop)

    def start(self, **kwargs):
        self.server = hub.create_server(bind="127.0.0.1", port=0, db_path=self.db, token_file=self.token_file, **kwargs)
        self.port = self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.01})
        self.thread.start()

    def stop(self):
        if self.server:
            self.server.shutdown()
            self.server.server_close()
            self.thread.join(timeout=5)
            self.server = None

    def request(self, method, path, event=None, *, body=None, headers=None, auth=True, port=None):
        if event is not None:
            body = json.dumps(event).encode()
        port = self.port if port is None else port
        options = {"Host": f"127.0.0.1:{port}"}
        if auth:
            options["Authorization"] = "Bearer " + TOKEN
        if body is not None:
            options["Content-Type"] = "application/json"
        if headers:
            options.update(headers)
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
        try:
            conn.request(method, path, body=body, headers=options)
            response = conn.getresponse()
            raw = response.read()
            return response.status, dict(response.getheaders()), json.loads(raw)
        finally:
            conn.close()

    def post(self, event):
        return self.request("POST", "/api/v1/observations", event)

    def raw_request(self, data):
        with socket.create_connection(("127.0.0.1", self.port), timeout=5) as sock:
            sock.sendall(data)
            result = b""
            while True:
                part = sock.recv(65536)
                if not part:
                    return result
                result += part

    def assert_slow_drip_closed(self, sock):
        # Bytes arrive far more often than the server's 10-second inactivity
        # timeout; the independent absolute deadline must still terminate it.
        started = time.monotonic()
        writes = 0
        response = bytearray()
        closed = False
        while time.monotonic() - started < 3:
            try:
                sock.sendall(b" ")
                writes += 1
                if select.select([sock], [], [], 0.05)[0]:
                    chunk = sock.recv(4096)
                    if not chunk:
                        closed = True
                        break
                    response.extend(chunk)
            except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
                closed = True
                break
        elapsed = time.monotonic() - started
        self.assertTrue(closed, "slow-drip connection was not closed")
        self.assertGreaterEqual(writes, 3)
        self.assertGreater(elapsed, 0.15)
        self.assertLess(elapsed, 3)
        self.assertNotIn(TOKEN.encode(), response)

    def test_absolute_header_deadline_for_unauthenticated_slow_drip(self):
        self.server.header_deadline_seconds = 0.6
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
            sock.sendall(f"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:{self.port}\r\nX-Drip:".encode())
            self.assert_slow_drip_closed(sock)
        self.assertEqual(self.request("GET", "/healthz", auth=False)[0], 200)

    def test_absolute_body_deadline_for_authenticated_slow_drip(self):
        self.server.body_deadline_seconds = 0.6
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
            sock.sendall((f"POST /api/v1/observations HTTP/1.1\r\nHost: 127.0.0.1:{self.port}\r\n"
                          f"Authorization: Bearer {TOKEN}\r\nContent-Type: application/json\r\n"
                          "Content-Length: 1000\r\n\r\n{").encode())
            self.assert_slow_drip_closed(sock)
        self.assertEqual(self.request("GET", "/api/v1/observations")[2]["observations"], [])
        self.assertEqual(self.post(observation())[0], 201)

    def test_idle_partial_body_also_hits_absolute_deadline(self):
        self.server.body_deadline_seconds = 0.6
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
            sock.sendall((f"POST /api/v1/observations HTTP/1.1\r\nHost: 127.0.0.1:{self.port}\r\n"
                          f"Authorization: Bearer {TOKEN}\r\nContent-Type: application/json\r\n"
                          "Content-Length: 1000\r\n\r\n{").encode())
            started = time.monotonic()
            self.assertEqual(sock.recv(1), b"")
            self.assertLess(time.monotonic() - started, 2)
        self.assertEqual(self.request("GET", "/api/v1/observations")[2]["observations"], [])

    def test_inactivity_timeout_still_applies(self):
        self.server.header_deadline_seconds = 3
        with patch.object(hub, "SOCKET_TIMEOUT", 0.3):
            with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
                sock.sendall(b"GET /healthz HTTP/1.1\r\nHost: localhost\r\nX-Partial:")
                started = time.monotonic()
                self.assertEqual(sock.recv(1), b"")
                self.assertLess(time.monotonic() - started, 2)
        self.assertEqual(self.request("GET", "/healthz", auth=False)[0], 200)

    def test_header_timer_is_cancelled_after_complete_headers(self):
        self.server.header_deadline_seconds = 0.3
        self.server.body_deadline_seconds = 2
        body = json.dumps(observation()).encode()
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
            headers = (f"POST /api/v1/observations HTTP/1.1\r\nHost: 127.0.0.1:{self.port}\r\n"
                       f"Authorization: Bearer {TOKEN}\r\nContent-Type: application/json\r\n"
                       f"Content-Length: {len(body)}\r\n\r\n").encode()
            sock.sendall(headers)
            time.sleep(0.55)
            sock.sendall(body)
            response = http.client.HTTPResponse(sock)
            response.begin()
            self.assertEqual(response.status, 201)
            response.read()

    def test_body_timer_is_cancelled_after_complete_body(self):
        self.server.body_deadline_seconds = 0.3
        validate = hub.validate_observation

        def slow_validation(body):
            time.sleep(0.55)
            return validate(body)

        with patch.object(hub, "validate_observation", side_effect=slow_validation):
            self.assertEqual(self.post(observation())[0], 201)

    def test_partial_request_cannot_block_server_close_indefinitely(self):
        self.server.header_deadline_seconds = 0.6
        with socket.create_connection(("127.0.0.1", self.port), timeout=3) as sock:
            sock.sendall(b"GET /healthz HTTP/1.1\r\nHost: localhost\r\nX-Partial:")
            end = time.monotonic() + 3
            while self.server._slots._value == hub.MAX_THREADS and time.monotonic() < end:
                time.sleep(0.01)
            self.assertLess(self.server._slots._value, hub.MAX_THREADS)
            started = time.monotonic()
            self.stop()
            self.assertLess(time.monotonic() - started, 2.5)
            self.assertEqual(sock.recv(1), b"")

    def test_ingest_replay_conflict_and_get(self):
        event = observation()
        status, headers, payload = self.post(event)
        self.assertEqual((status, payload), (201, {"status": "accepted", "event_id": event["event_id"]}))
        self.assertEqual(headers["Cache-Control"], "no-store")
        self.assertIn("Content-Security-Policy", headers)
        status, _, payload = self.request("POST", "/api/v1/observations", body=json.dumps(event, sort_keys=True, indent=2).encode())
        self.assertEqual((status, payload["status"]), (200, "duplicate"))
        changed = dict(event, data={"latitude": 12})
        self.assertEqual(self.post(changed)[0:1], (409,))
        self.assertEqual(self.post(changed)[2], {"error": "event_id_conflict"})
        status, _, result = self.request("GET", "/api/v1/observations?limit=1")
        self.assertEqual(status, 200)
        received = result["observations"][0].pop("received_at")
        self.assertIsNotNone(datetime.fromisoformat(received).utcoffset())
        self.assertEqual(result["observations"], [event])
        status, _, result = self.request("GET", "/api/v1/assets")
        self.assertEqual(status, 200)
        self.assertEqual(result["assets"][0]["event_count"], 1)
        self.assertEqual(result["assets"][0]["last_event_id"], event["event_id"])

    def test_latest_by_actual_instant_not_arrival_and_sequence_is_not_unique(self):
        latest = observation(observed_at="2026-01-01T14:00:00+02:00", sequence=7, data={"sample": "latest"})
        older = observation(observed_at="2026-01-01T11:30:00Z", sequence=7, data={"sample": "older"})
        self.assertEqual(self.post(latest)[0], 201)
        self.assertEqual(self.post(older)[0], 201)
        asset = self.request("GET", "/api/v1/assets")[2]["assets"][0]
        self.assertEqual(asset["last_observed_at"], latest["observed_at"])
        self.assertEqual(asset["data"], latest["data"])
        self.assertEqual(asset["event_count"], 2)
        events = self.request("GET", "/api/v1/observations")[2]["observations"]
        self.assertEqual([e["event_id"] for e in events], [older["event_id"], latest["event_id"]])
        self.assertEqual(asset["last_received_at"], events[0]["received_at"])

    def test_persistence_after_server_restart(self):
        event = observation()
        self.assertEqual(self.post(event)[0], 201)
        self.stop()
        self.start()
        self.assertEqual(self.post(event)[0], 200)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 1)
        with closing(sqlite3.connect(self.db)) as conn:
            self.assertEqual(conn.execute("PRAGMA journal_mode").fetchone()[0], "wal")

    def test_simultaneous_replays_create_exactly_one_row(self):
        self.server.max_events = 1
        event = observation()
        with concurrent.futures.ThreadPoolExecutor(max_workers=16) as executor:
            responses = list(executor.map(lambda _: self.post(event)[0], range(16)))
        self.assertEqual(responses.count(201), 1)
        self.assertEqual(responses.count(200), 15)
        self.assertEqual(len(self.request("GET", "/api/v1/observations")[2]["observations"]), 1)

    def test_event_quota_preserves_replay_and_conflict_at_capacity(self):
        self.server.max_events = 2
        first, second, third = observation(), observation(), observation()
        self.assertEqual(self.post(first)[0], 201)
        self.assertEqual(self.post(second)[0], 201)
        status, _, result = self.post(third)
        self.assertEqual((status, result), (507, {"error": "event_capacity_reached"}))
        self.assertEqual(self.post(first)[2], {"status": "duplicate", "event_id": first["event_id"]})
        self.assertEqual(self.post(first)[0], 200)
        self.assertEqual(self.post(dict(first, data={"changed": True}))[0], 409)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 2)
        self.stop()
        self.start(max_events=2)
        self.assertEqual(self.post(third)[0], 507)
        self.assertEqual(self.post(first)[0], 200)

    def test_asset_quota_only_blocks_new_assets(self):
        self.server.max_assets = 1
        first = observation()
        self.assertEqual(self.post(first)[0], 201)
        status, _, result = self.post(observation(asset_id="rover-2"))
        self.assertEqual((status, result), (507, {"error": "asset_capacity_reached"}))
        self.assertEqual(self.post(observation())[0], 201)
        self.assertEqual(self.post(first)[0], 200)
        self.assertEqual(self.post(dict(first, data={"changed": True}))[0], 409)
        asset = self.request("GET", "/api/v1/assets")[2]["assets"][0]
        self.assertEqual(asset["event_count"], 2)

    def test_concurrent_new_events_cannot_exceed_event_quota(self):
        self.server.max_events = 3
        events = [observation() for _ in range(12)]
        with concurrent.futures.ThreadPoolExecutor(max_workers=12) as executor:
            responses = list(executor.map(lambda event: self.post(event)[0], events))
        self.assertEqual(responses.count(201), 3)
        self.assertEqual(responses.count(507), 9)
        self.assertEqual(len(self.request("GET", "/api/v1/observations")[2]["observations"]), 3)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 3)

    def test_event_quota_is_transactional_across_server_instances(self):
        self.server.max_events = 3
        peer = hub.create_server(bind="127.0.0.1", port=0, db_path=self.db,
                                 token_file=self.token_file, max_events=3)
        thread = threading.Thread(target=peer.serve_forever, kwargs={"poll_interval": 0.01})
        thread.start()
        try:
            peer_port = peer.server_address[1]
            events = [observation() for _ in range(12)]
            def send(pair):
                index, event = pair
                port = self.port if index % 2 else peer_port
                return self.request("POST", "/api/v1/observations", event, port=port)[0]
            with concurrent.futures.ThreadPoolExecutor(max_workers=12) as executor:
                responses = list(executor.map(send, enumerate(events)))
            self.assertEqual(responses.count(201), 3)
            self.assertEqual(responses.count(507), 9)
            self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 3)
        finally:
            peer.shutdown()
            peer.server_close()
            thread.join(timeout=5)

    def test_concurrent_new_assets_cannot_exceed_asset_quota(self):
        self.server.max_assets = 2
        events = [observation(asset_id=f"node-{i}") for i in range(12)]
        with concurrent.futures.ThreadPoolExecutor(max_workers=12) as executor:
            responses = list(executor.map(lambda event: self.post(event)[0], events))
        self.assertEqual(responses.count(201), 2)
        self.assertEqual(responses.count(507), 10)
        self.assertEqual(len(self.request("GET", "/api/v1/assets")[2]["assets"]), 2)

    def test_existing_database_inventory_migration_and_lower_limits(self):
        first = observation(observed_at="2026-01-01T14:00:00+02:00")
        older = observation(observed_at="2026-01-01T11:00:00Z")
        other = observation(asset_id="rover-2")
        for event in (first, older, other):
            self.assertEqual(self.post(event)[0], 201)
        self.stop()
        # Recreate the pre-inventory schema in this isolated test database.
        with closing(sqlite3.connect(self.db)) as conn, conn:
            conn.execute("DROP TABLE asset_inventory")
            conn.execute("DROP TABLE hub_stats")
        self.start(max_events=4, max_assets=1)
        assets = self.request("GET", "/api/v1/assets")[2]["assets"]
        self.assertEqual(len(assets), 2)  # Existing data is never removed.
        self.assertEqual(assets[0]["last_event_id"], first["event_id"])
        self.assertEqual(assets[0]["event_count"], 2)
        self.assertEqual(self.post(first)[0], 200)
        self.assertEqual(self.post(observation(asset_id="rover-3"))[0], 507)
        self.assertEqual(self.post(observation(asset_id="rover-2"))[0], 201)
        self.assertEqual(self.post(observation())[2], {"error": "event_capacity_reached"})

    def test_offline_rebuild_recounts_after_manual_deletion(self):
        first, second = observation(), observation()
        self.assertEqual(self.post(first)[0], 201)
        self.assertEqual(self.post(second)[0], 201)
        self.stop()
        with closing(sqlite3.connect(self.db)) as conn, conn:
            conn.execute("DELETE FROM observations WHERE event_id = ?", (first["event_id"],))
            conn.execute("DROP TABLE asset_inventory")
        self.start(max_events=2)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 1)
        self.assertEqual(self.post(first)[0], 201)  # Removed IDs no longer deduplicate.
        self.assertEqual(self.post(observation())[0], 507)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 2)

    def test_latest_event_tie_uses_later_insertion(self):
        first = observation(observed_at="2026-01-01T12:00:00Z")
        second = observation(observed_at="2026-01-01T14:00:00+02:00")
        self.assertEqual(self.post(first)[0], 201)
        self.assertEqual(self.post(second)[0], 201)
        asset = self.request("GET", "/api/v1/assets")[2]["assets"][0]
        self.assertEqual(asset["last_event_id"], second["event_id"])
        self.assertEqual(asset["event_count"], 2)

    def test_javascript_safe_integer_limits(self):
        max_safe = 2**53 - 1
        event = observation(sequence=max_safe, data={"high": max_safe, "low": -max_safe, "fraction": 1.25, "flag": True})
        self.assertEqual(self.post(event)[0], 201)
        result = self.request("GET", "/api/v1/observations")[2]["observations"][0]
        self.assertEqual(result["sequence"], max_safe)
        self.assertEqual(result["data"], event["data"])
        for bad in (observation(sequence=max_safe + 1), observation(data={"value": max_safe + 1}),
                    observation(data={"value": -max_safe - 1}), observation(data={"value": float(2**53)}),
                    observation(data={"value": -1e30})):
            with self.subTest(event=bad):
                self.assertEqual(self.post(bad)[0], 400)
        self.assertEqual(self.request("GET", "/api/v1/assets")[2]["assets"][0]["event_count"], 1)

    def test_auth_and_public_health(self):
        self.assertEqual(self.request("GET", "/healthz", auth=False)[0], 200)
        self.assertEqual(self.request("GET", "/api/v1/assets", auth=False)[0], 401)
        self.assertEqual(self.request("GET", "/api/v1/observations", headers={"Authorization": "Bearer wrong"})[0], 401)
        self.assertEqual(self.request("POST", "/api/v1/observations", observation(), auth=False)[0], 401)

    def test_host_origin_and_no_cors(self):
        self.assertEqual(self.request("GET", "/healthz", headers={"Host": "evil.example"}, auth=False)[0], 400)
        status, headers, _ = self.request("GET", "/api/v1/assets", headers={"Origin": "https://evil.example"})
        self.assertEqual(status, 200)
        self.assertFalse(any(k.lower().startswith("access-control-") for k in headers))
        for headers in ({"Origin": "https://evil.example"}, {"Origin": "null"},
                        {"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "same-site"}):
            with self.subTest(headers=headers):
                self.assertEqual(self.request("POST", "/api/v1/observations", observation(), headers=headers)[0], 403)
        origin = f"http://127.0.0.1:{self.port}"
        self.assertEqual(self.request("POST", "/api/v1/observations", observation(), headers={"Origin": origin, "Sec-Fetch-Site": "same-origin"})[0], 201)
        self.assertEqual(self.request("OPTIONS", "/api/v1/observations")[0], 501)

    def test_malformed_request_framing(self):
        base = (f"POST /api/v1/observations HTTP/1.1\r\nHost: 127.0.0.1:{self.port}\r\n"
                f"Authorization: Bearer {TOKEN}\r\nContent-Type: application/json\r\n").encode()
        for suffix in (b"Content-Length: 3\r\nContent-Length: 3\r\n\r\n{} ",
                       b"Transfer-Encoding: chunked\r\nContent-Length: 3\r\n\r\n{} ",
                       b"Content-Length: -1\r\n\r\n", b"Content-Length: 8193\r\n\r\n"):
            with self.subTest(suffix=suffix):
                self.assertIn(b" 400 ", self.raw_request(base + suffix))
        self.assertEqual(self.request("POST", "/api/v1/observations", body=b"x" * 8193)[0], 400)
        self.assertEqual(self.request("POST", "/api/v1/observations", body=b"{}", headers={"Content-Type": "text/plain"})[0], 400)

    def test_invalid_json_and_duplicate_keys(self):
        for body in (b"{", b"\xff", b'{}{}', b'{"event_id":1,"event_id":2}',
                     b'{"data":{"x":NaN}}', b'[' * 2000):
            with self.subTest(body=body[:60]):
                self.assertEqual(self.request("POST", "/api/v1/observations", body=body)[0], 400)

    def test_invalid_schema_and_data(self):
        valid = observation()
        cases = [
            dict(valid, extra=1), {k: v for k, v in valid.items() if k != "data"},
            dict(valid, event_id="x"), dict(valid, asset_id="A"),
            dict(valid, asset_id="x' OR 1=1 --"), dict(valid, kind="command"),
            dict(valid, sequence=True), dict(valid, sequence=-1), dict(valid, sequence=2**63),
            dict(valid, observed_at="2026-01-01T10:00:00"),
            dict(valid, observed_at="nonsense"), dict(valid, data={}),
            dict(valid, data={"x": []}), dict(valid, data={"x": {}}),
            dict(valid, data={"x": "a" * 1025}), dict(valid, data={"x": "\ud800"}),
            dict(valid, data={str(i): i for i in range(17)}),
            dict(valid, data={"": 1}), dict(valid, data={"x" * 65: 1}),
            dict(valid, data={"x": float("nan")}),
            dict(valid, data={"x": float("inf")}),
        ]
        for event in cases:
            with self.subTest(event=repr(event)[:150]):
                self.assertEqual(self.post(event)[0], 400)
        self.assertEqual(self.request("GET", "/api/v1/observations")[2]["observations"], [])

    def test_sql_payload_is_data_not_query(self):
        event = observation(data={"note": "'); DROP TABLE observations; --", "ok": True, "empty": None})
        self.assertEqual(self.post(event)[0], 201)
        self.assertEqual(self.post(observation())[0], 201)
        self.assertEqual(self.request("GET", "/api/v1/observations")[2]["observations"][1]["data"], event["data"])

    def test_limit_validation_and_only_allowlisted_static_paths(self):
        for query in ("limit=0", "limit=101", "limit=-1", "limit=1&limit=2", "x=1", "limit=abc"):
            with self.subTest(query=query):
                self.assertEqual(self.request("GET", "/api/v1/observations?" + query)[0], 400)
        self.assertEqual(self.request("GET", "/api/v1/observations?limit=100")[0], 200)
        self.assertEqual(self.request("GET", "/hub.py", auth=False)[0], 401)
        self.assertEqual(self.request("GET", "/hub.py")[0], 404)

    def test_static_allowlist_and_inline_script_csp(self):
        script = b"const x = 1;\nconsole.log(x);"
        html = b"<!doctype html><script>" + script.replace(b"\n", b"\r\n") + b"</script>"
        (self.directory / "index.html").write_bytes(html)
        (self.directory / "app.js").write_bytes(b"console.log('app');")
        with patch.object(hub, "STATIC_DIR", self.directory):
            for path, expected in (("/", html), ("/assets/app.js", b"console.log('app');")):
                conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
                try:
                    conn.request("GET", path)
                    response = conn.getresponse()
                    self.assertEqual(response.status, 200)
                    self.assertEqual(response.read(), expected)
                    if path == "/":
                        digest = base64.b64encode(hashlib.sha256(script).digest()).decode()
                        self.assertIn("'sha256-" + digest + "'", response.getheader("Content-Security-Policy"))
                finally:
                    conn.close()
            self.assertEqual(self.request("GET", "/assets/../token")[0], 404)

    def test_duplicate_event_uuid_spelling_cannot_bypass_uniqueness(self):
        event = observation()
        self.assertEqual(self.post(event)[0], 201)
        self.assertEqual(self.post(dict(event, event_id=event["event_id"].upper()))[0], 409)


class HubConfigurationTests(unittest.TestCase):
    def test_token_validation(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            token = directory / "token"
            for contents in ("", "short", "x" * 32 + " invalid", "x" * 32 + "\n\n"):
                token.write_text(contents)
                if os.name == "posix":
                    token.chmod(0o600)
                with self.subTest(contents=contents):
                    with self.assertRaises(ValueError):
                        hub.create_server(port=0, db_path=directory / "db", token_file=token)
            with self.assertRaises((ValueError, OSError)):
                hub.create_server(port=0, db_path=directory / "db", token_file=directory / "missing")
            token.write_text(TOKEN)
            if os.name == "posix":
                token.chmod(0o644)
                with self.assertRaises(ValueError):
                    hub.create_server(port=0, db_path=directory / "db", token_file=token)

    def test_quota_configuration_and_validation(self):
        for name, default, maximum in (("FIELD_RELAY_MAX_EVENTS", 100_000, 1_000_000),
                                       ("FIELD_RELAY_MAX_ASSETS", 1_000, 10_000)):
            with self.subTest(name=name):
                with patch.dict(os.environ, {}, clear=True):
                    self.assertEqual(hub._quota_setting(None, name, default, maximum), default)
                    for good in (1, maximum, str(maximum)):
                        self.assertEqual(hub._quota_setting(good, name, default, maximum), int(good))
                    for bad in (0, maximum + 1, -1, True, 1.0, "", "1.0", " 5", "-1"):
                        with self.assertRaises(ValueError):
                            hub._quota_setting(bad, name, default, maximum)
                    with patch.dict(os.environ, {name: "0"}):
                        with self.assertRaises(ValueError):
                            hub._quota_setting(None, name, default, maximum)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            token = directory / "token"
            token.write_text(TOKEN)
            if os.name == "posix":
                token.chmod(0o600)
            with patch.dict(os.environ, {"FIELD_RELAY_MAX_EVENTS": "7", "FIELD_RELAY_MAX_ASSETS": "3"}):
                server = hub.create_server(port=0, db_path=directory / "db", token_file=token)
                try:
                    self.assertEqual((server.max_events, server.max_assets), (7, 3))
                finally:
                    server.server_close()

    def test_host_config_and_memory_db_rejected(self):
        with self.assertRaises(ValueError):
            hub._allowed_hosts("bad/path")
        with self.assertRaises(ValueError):
            hub._init_db(":memory:")
        self.assertIn(("127.0.0.1", None), hub._allowed_hosts("127.0.0.1,example.org:443"))


if __name__ == "__main__":
    unittest.main()
