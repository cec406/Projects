import concurrent.futures
from contextlib import contextmanager
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch
import uuid

import edge


class FakeHub(ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, responses):
        super().__init__(("127.0.0.1", 0), Handler)
        self.responses = list(responses)
        self.received = []
        self.headers_seen = []
        self.lock = threading.Lock()
        self.entered = threading.Event()
        self.release = threading.Event()


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        event = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        with self.server.lock:
            self.server.received.append((self.path, event))
            self.server.headers_seen.append(self.headers.get("Authorization"))
            response = self.server.responses.pop(0) if self.server.responses else (201, "match")
        status, body = response
        if body == "stall":
            self.server.entered.set()
            self.server.release.wait(timeout=10)
            body = "match"
        short_body = body == "bad-length"
        if body in ("match", "bad-length", "missing-status", "wrong-status", "accepted", "duplicate", "wrong-id"):
            ack = {"event_id": "wrong" if body == "wrong-id" else event["event_id"]}
            if body != "missing-status":
                ack["status"] = (body if body in ("accepted", "duplicate") else
                                 "rejected" if body == "wrong-status" else
                                 "accepted" if status == 201 else "duplicate")
            body = json.dumps(ack).encode()
        elif isinstance(body, str):
            body = body.encode()
        self.send_response(status)
        if status in (301, 302, 307, 308):
            self.send_header("Location", "/redirected")
        self.send_header("Content-Length", str(len(body) + (5 if short_body else 0)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


@contextmanager
def hub(responses=()):
    server = FakeHub(responses)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield server, f"http://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


class EdgeTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.db = str(Path(self.temp.name) / "edge.db")
        self.conn = edge.open_queue(self.db)
        self.addCleanup(self.conn.close)

    def events(self):
        rows = self.conn.execute("SELECT payload FROM queue ORDER BY id").fetchall()
        return [json.loads(row[0]) for row in rows]

    def test_offline_persistence_and_recovery(self):
        edge.generate(self.conn, "robot-1", 3)
        original = self.events()
        with hub([(500, "unavailable")]) as (_, url):
            self.assertEqual(edge.flush(self.conn, url, "token"), (0, False))
        self.assertEqual(self.events(), original)
        self.conn.close()
        self.conn = edge.open_queue(self.db)
        self.addCleanup(self.conn.close)
        self.assertEqual(self.events(), original)
        with hub() as (server, url):
            self.assertEqual(edge.flush(self.conn, url, "token"), (3, True))
            self.assertEqual([event for _, event in server.received], original)
            self.assertTrue(all(path == "/api/v1/observations" for path, _ in server.received))
            self.assertEqual(server.headers_seen, ["Bearer token"] * 3)
        self.assertEqual(edge.pending_count(self.conn), 0)
        edge.generate(self.conn, "robot-1", 1)
        self.assertEqual(self.events()[0]["sequence"], 3)

    def test_contract_and_per_asset_sequences(self):
        edge.generate(self.conn, "robot-1", 3)
        edge.generate(self.conn, "robot-2", 1)
        events = self.events()
        self.assertEqual([x["sequence"] for x in events], [0, 1, 2, 0])
        self.assertEqual([x["kind"] for x in events[:3]], ["heartbeat", "position", "sensor"])
        self.assertEqual(len({x["event_id"] for x in events}), 4)
        for event in events:
            self.assertEqual(set(event), {"event_id", "asset_id", "kind", "observed_at", "sequence", "data"})
            self.assertEqual(str(uuid.UUID(event["event_id"])), event["event_id"])
            self.assertIsNotNone(datetime.fromisoformat(event["observed_at"]).utcoffset())
            self.assertEqual(event["data"]["source"], "synthetic")
            self.assertTrue(all(isinstance(v, (str, int, float, bool)) for v in event["data"].values()))

    def test_positions_are_stable_and_asset_specific(self):
        first = edge.simulated_data(1, "robot-1")
        self.assertEqual(first, edge.simulated_data(1, "robot-1"))
        self.assertNotEqual(first, edge.simulated_data(1, "robot-2"))
        self.assertNotEqual(first, edge.simulated_data(4, "robot-1"))
        self.assertEqual(first[0], "position")
        self.assertEqual(first[1]["source"], "synthetic")
        edge.generate(self.conn, "robot-1", 2)
        edge.generate(self.conn, "robot-2", 2)
        positions = [event["data"] for event in self.events() if event["kind"] == "position"]
        self.assertEqual(positions, [first[1], edge.simulated_data(1, "robot-2")[1]])

    def test_capture_adapter_cli_and_fifo(self):
        edge.generate(self.conn, "robot-1", 1)
        command = [sys.executable, "-B", str(Path(edge.__file__).resolve()), "--db", self.db,
                   "--asset-id", "robot-1", "capture"]
        result = subprocess.run(command, input='{"kind":"sensor","data":{"temperature_c":21.5},'
                                '"observed_at":"2026-01-02T04:04:05+01:00"}',
                                capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        events = self.events()
        self.assertEqual([event["sequence"] for event in events], [0, 1])
        self.assertEqual(events[1]["kind"], "sensor")
        self.assertEqual(events[1]["data"], {"temperature_c": 21.5})
        self.assertEqual(events[1]["observed_at"], "2026-01-02T03:04:05.000000+00:00")
        self.assertEqual(str(uuid.UUID(events[1]["event_id"])), events[1]["event_id"])
        self.assertNotIn("temperature_c", result.stdout + result.stderr)
        with hub() as (server, url):
            self.assertEqual(edge.flush(self.conn, url, "token"), (2, True))
            self.assertEqual([event for _, event in server.received], events)
        edge.capture(self.conn, "robot-1", b'{"kind":"heartbeat","data":{"online":true}}')
        last = self.events()[0]
        self.assertEqual(last["sequence"], 2)
        self.assertEqual(datetime.fromisoformat(last["observed_at"]).utcoffset().total_seconds(), 0)
        result = subprocess.run(command, input='{"kind":"secret-value","data":{"x":1}}',
                                capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("secret-value", result.stdout + result.stderr)
        self.assertEqual(edge.pending_count(self.conn), 1)

    def test_capture_invalid_input_preserves_queue_and_sequence(self):
        invalid = [
            b'', b'[]', b'{}', b'{"kind":"sensor","kind":"position","data":{"x":1}}',
            b'{"kind":"sensor","data":{"x":1,"x":2}}',
            b'{"kind":"sensor","data":{}}', b'{"kind":"other","data":{"x":1}}',
            b'{"kind":"sensor","data":{"x":[1]}}', b'{"kind":"sensor","data":{"x":{"a":1}}}',
            b'{"kind":"sensor","data":{"x":NaN}}', b'{"kind":"sensor","data":{"x":Infinity}}',
            b'{"kind":"sensor","data":{"x":1e999}}',
            b'{"kind":"sensor","data":{"x":9007199254740992}}',
            b'{"kind":"sensor","data":{"x":-9007199254740992}}',
            b'{"kind":"sensor","data":{"x":9007199254740992.0}}',
            b'{"kind":"sensor","data":{"x":-9.007199254740992e15}}',
            b'{"kind":"sensor","data":{"x":1},"observed_at":"2026-01-01T00:00:00"}',
            b'{"kind":"sensor","data":{"x":1},"observed_at":"bad"}',
            b'{"kind":"sensor","data":{"x":1},"observed_at":null}',
            b'{"kind":"sensor","data":{"x":1},"asset_id":"other"}',
            b'{"kind":"sensor","data":{"x":"\\ud800"}}',
            b'{"kind":"sensor","data":{"":1}}',
            b'{"kind":"sensor","data":{"x":1}}' + b' ' * edge.MAX_CAPTURE_INPUT,
            json.dumps({"kind": "sensor", "data": {str(i): i for i in range(17)}}).encode(),
            json.dumps({"kind": "sensor", "data": {"x": "a" * 1025}}).encode(),
            json.dumps({"kind": "sensor", "data": {"x" * 65: 1}}).encode(),
        ]
        for raw in invalid:
            with self.subTest(raw=raw[:100]), self.assertRaises(ValueError):
                edge.capture(self.conn, "robot-1", raw)
        self.assertEqual(edge.pending_count(self.conn), 0)
        self.assertIsNone(self.conn.execute("SELECT next_sequence FROM asset_sequence").fetchone())
        edge.capture(self.conn, "robot-1", b'{"kind":"sensor","data":{"x":1}}')
        self.assertEqual(self.events()[0]["sequence"], 0)

    def test_capture_safe_numeric_boundaries_and_rollback(self):
        data = {"max": edge.MAX_SAFE_INTEGER, "min": -edge.MAX_SAFE_INTEGER,
                "float": float(edge.MAX_SAFE_INTEGER), "fraction": -1.5,
                "boolean": True, "null": None, "key with space": "ok"}
        raw = json.dumps({"kind": "sensor", "data": data}).encode()
        edge.capture(self.conn, "robot-1", raw)
        self.assertEqual(self.events()[0]["data"], data)
        # Valid UTF-8 input can expand beyond the hub's JSON body limit when encoded.
        too_large = json.dumps({"kind": "sensor", "data": {"x": "🚀" * 700}}, ensure_ascii=False).encode("utf-8")
        self.assertLessEqual(len(too_large), edge.MAX_CAPTURE_INPUT)
        with self.assertRaises(ValueError):
            edge.capture(self.conn, "robot-1", too_large)
        self.assertEqual(edge.pending_count(self.conn), 1)
        self.assertEqual(self.conn.execute("SELECT next_sequence FROM asset_sequence").fetchone()[0], 1)
        # Fail after queue insertion but before sequence persistence: the whole transaction rolls back.
        self.conn.execute("CREATE TRIGGER fail_sequence BEFORE UPDATE ON asset_sequence "
                          "BEGIN SELECT RAISE(ABORT, 'test failure'); END")
        with self.assertRaises(sqlite3.IntegrityError):
            edge.capture(self.conn, "robot-1", raw)
        self.assertEqual(edge.pending_count(self.conn), 1)
        self.assertEqual(self.conn.execute("SELECT next_sequence FROM asset_sequence").fetchone()[0], 1)
        self.conn.execute("DROP TRIGGER fail_sequence")
        edge.capture(self.conn, "robot-1", raw)
        self.assertEqual([event["sequence"] for event in self.events()], [0, 1])

    def test_sequence_safe_integer_exhaustion(self):
        self.conn.execute("INSERT INTO asset_sequence VALUES (?, ?)", ("robot-1", edge.MAX_SAFE_INTEGER))
        with self.assertRaises(ValueError):
            edge.generate(self.conn, "robot-1", 2)
        self.assertEqual(edge.pending_count(self.conn), 0)
        edge.capture(self.conn, "robot-1", b'{"kind":"sensor","data":{"x":1}}')
        self.assertEqual(self.events()[0]["sequence"], edge.MAX_SAFE_INTEGER)
        with self.assertRaises(ValueError):
            edge.generate(self.conn, "robot-1", 1)
        self.assertEqual(edge.pending_count(self.conn), 1)
        self.conn.execute("UPDATE asset_sequence SET next_sequence = -1 WHERE asset_id = ?", ("robot-1",))
        with self.assertRaises(ValueError):
            edge.capture(self.conn, "robot-1", b'{"kind":"sensor","data":{"x":1}}')
        self.assertEqual(edge.pending_count(self.conn), 1)

    def test_accepted_then_duplicate_after_lost_ack(self):
        edge.generate(self.conn, "robot-1", 2)
        original = self.events()
        # First event is accepted; second may be accepted but its ACK is lost.
        with hub([(201, "match"), (201, "not json"), (200, "match")]) as (server, url):
            self.assertEqual(edge.flush(self.conn, url, "token"), (1, False))
            self.assertEqual(self.events(), original[1:])
            self.assertEqual(edge.flush(self.conn, url, "token"), (1, True))
            self.assertEqual([x[1]["event_id"] for x in server.received],
                             [original[0]["event_id"], original[1]["event_id"], original[1]["event_id"]])
        self.assertEqual(edge.pending_count(self.conn), 0)

    def test_unverified_responses_remain_queued(self):
        edge.generate(self.conn, "robot-1", 2)
        original = self.events()
        duplicate_key = json.dumps(original[0]["event_id"])
        responses = [(409, "match"), (500, "match"), (201, "not json"),
                     (201, "wrong-id"), (200, "wrong-id"), (200, "{}"),
                     (200, "missing-status"), (201, "missing-status"),
                     (200, "wrong-status"), (201, "wrong-status"),
                     (200, "accepted"), (201, "duplicate"),
                     (201, "bad-length"), (201, "[]"),
                     (201, b"x" * (edge.MAX_RESPONSE + 1)), (302, "match"),
                     (201, '{"status":"accepted","event_id":' + duplicate_key + ',"event_id":' + duplicate_key + '}'),
                     (201, '[' * 1500 + ']' * 1500)]
        with hub(responses) as (server, url):
            for _ in responses:
                self.assertEqual(edge.flush(self.conn, url, "token"), (0, False))
                self.assertEqual(self.events(), original)
            self.assertEqual(len(server.received), len(responses))
            self.assertTrue(all(event["event_id"] == original[0]["event_id"] for _, event in server.received))

    def test_connection_failure_preserves_queue(self):
        edge.generate(self.conn, "robot-1", 1)
        with hub() as (server, url):
            pass  # Server socket has been closed.
        self.assertEqual(edge.flush(self.conn, url, "token", timeout=0.5), (0, False))
        self.assertEqual(edge.pending_count(self.conn), 1)

    def test_fifo_limit_and_no_proxy(self):
        edge.generate(self.conn, "robot-1", 5)
        original = self.events()
        with hub() as (server, url), patch.dict(os.environ, {"HTTP_PROXY": "http://127.0.0.1:1", "NO_PROXY": ""}):
            self.assertEqual(edge.flush(self.conn, url, "token", limit=2), (2, True))
            self.assertEqual(self.events(), original[2:])
            self.assertEqual(edge.flush(self.conn, url, "token", limit=2), (2, True))
            self.assertEqual(edge.flush(self.conn, url, "token", limit=2), (1, True))
            self.assertEqual([x[1] for x in server.received], original)

    def test_invalid_arguments(self):
        for value in ("", "ABC", "-start", "end-", "two--hyphens", "a" * 41, "a_b"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                edge.generate(self.conn, value, 1)
        for value in ("0", "1001", "not-a-number"):
            with self.subTest(value=value), self.assertRaises(Exception):
                edge.bounded_int(value)
        for value in ("0", "31", "nan", "inf"):
            with self.subTest(value=value), self.assertRaises(Exception):
                edge.bounded_timeout(value)
        for value in ("file:///tmp/a", "http://user:pw@localhost", "http://localhost/x", "http://localhost?x=1", ""):
            with self.subTest(value=value), self.assertRaises(ValueError):
                edge.hub_origin(value)
        for value in ("", "line\nother", "with space"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                edge.flush(self.conn, "http://localhost", value)
        with self.assertRaises(ValueError):
            edge.open_queue(":memory:")
        token_path = Path(self.temp.name) / "token"
        token_path.write_text("\n", encoding="utf-8")
        token_path.chmod(0o600)
        with self.assertRaises(ValueError):
            edge.read_token(str(token_path))

    def test_token_file_safety(self):
        token_path = Path(self.temp.name) / "secret"
        token_path.write_bytes(b"private-token-\xff")
        token_path.chmod(0o600)
        with self.assertRaises(ValueError) as error:
            edge.read_token(str(token_path))
        self.assertNotIn("private-token", str(error.exception))
        token_path.write_bytes(b"valid-token\r\n")
        self.assertEqual(edge.read_token(str(token_path)), "valid-token")
        with self.assertRaises((ValueError, OSError)):
            edge.read_token(self.temp.name)
        if os.name == "posix":
            token_path.chmod(0o644)
            with self.assertRaises(ValueError):
                edge.read_token(str(token_path))

    @unittest.skipUnless(os.name == "posix", "symlink creation may require privileges on Windows")
    def test_flush_lock_rejects_symlink(self):
        target = Path(self.temp.name) / "target"
        target.write_text("do not modify", encoding="utf-8")
        Path(self.db + ".flush.lock").symlink_to(target)
        edge.generate(self.conn, "robot-1", 1)
        with self.assertRaises((ValueError, OSError)):
            edge.flush(self.conn, "http://127.0.0.1:1", "token")
        self.assertEqual(target.read_text(encoding="utf-8"), "do not modify")
        self.assertEqual(edge.pending_count(self.conn), 1)

    def test_generation_rolls_back_on_failure(self):
        with patch.object(edge.uuid, "uuid4", side_effect=[uuid.uuid4(), RuntimeError("failure")]):
            with self.assertRaises(RuntimeError):
                edge.generate(self.conn, "robot-1", 2)
        self.assertEqual(edge.pending_count(self.conn), 0)
        edge.generate(self.conn, "robot-1", 1)
        self.assertEqual(self.events()[0]["sequence"], 0)

    def test_concurrent_generators(self):
        workers = 8
        barrier = threading.Barrier(workers)

        def worker(_):
            conn = edge.open_queue(self.db)
            try:
                barrier.wait(timeout=10)
                edge.generate(conn, "robot-1", 10)
            finally:
                conn.close()

        with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
            list(pool.map(worker, range(workers)))
        self.assertEqual([event["sequence"] for event in self.events()], list(range(workers * 10)))
        self.assertEqual(len({event["event_id"] for event in self.events()}), workers * 10)

    def test_stalled_network_does_not_block_generator_and_serializes_processes(self):
        edge.generate(self.conn, "robot-1", 1)
        original = self.events()[0]
        with hub([(201, "stall")]) as (server, url):
            def first_flush():
                conn = edge.open_queue(self.db)
                try:
                    return edge.flush(conn, url, "token", limit=1, timeout=8)
                finally:
                    conn.close()

            def generate_while_stalled():
                conn = edge.open_queue(self.db)
                try:
                    return edge.generate(conn, "robot-1", 1)
                finally:
                    conn.close()

            with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                first = pool.submit(first_flush)
                try:
                    self.assertTrue(server.entered.wait(5), "first flusher did not reach server")
                    generated = pool.submit(generate_while_stalled)
                    self.assertEqual(generated.result(timeout=3), 1)
                    self.assertEqual([event["sequence"] for event in self.events()], [0, 1])
                    # A separate process cannot post the same head while the first is in flight.
                    code = ("import edge; c=edge.open_queue(" + repr(self.db) + "); "
                            "print(edge.flush(c, " + repr(url) + ", 'token', limit=1)); c.close()")
                    result = subprocess.run([sys.executable, "-B", "-c", code],
                                            cwd=Path(edge.__file__).parent, capture_output=True, text=True, timeout=4)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn("(0, False)", result.stdout)
                    self.assertEqual(len(server.received), 1)
                finally:
                    server.release.set()
                self.assertEqual(first.result(timeout=5), (1, True))
            self.assertEqual([event["sequence"] for event in self.events()], [1])
            self.assertEqual(server.received[0][1]["event_id"], original["event_id"])

    def test_changed_payload_is_not_deleted_after_ack(self):
        edge.generate(self.conn, "robot-1", 1)
        with hub([(201, "stall")]) as (server, url):
            def sender():
                conn = edge.open_queue(self.db)
                try:
                    return edge.flush(conn, url, "token", limit=1, timeout=8)
                finally:
                    conn.close()
            with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
                future = pool.submit(sender)
                try:
                    self.assertTrue(server.entered.wait(5))
                    self.conn.execute("UPDATE queue SET payload = ?", ('changed',))
                finally:
                    server.release.set()
                self.assertEqual(future.result(timeout=5), (0, False))
        self.assertEqual(self.conn.execute("SELECT payload FROM queue").fetchone()[0], "changed")

    def test_concurrent_flushers_do_not_double_deliver(self):
        edge.generate(self.conn, "robot-1", 10)
        with hub() as (server, url):
            def worker():
                conn = edge.open_queue(self.db)
                try:
                    return edge.flush(conn, url, "token", 10)
                finally:
                    conn.close()
            with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                results = list(pool.map(lambda _: worker(), range(2)))
            self.assertEqual(sum(count for count, _ in results), 10)
            self.assertEqual(len(server.received), 10)
            self.assertEqual(len({event["event_id"] for _, event in server.received}), 10)
        self.assertEqual(edge.pending_count(self.conn), 0)

    def test_cli(self):
        script = str(Path(edge.__file__).resolve())
        env = {key: val for key, val in os.environ.items() if not key.startswith("FIELD_RELAY_")}
        def run(*args):
            return subprocess.run([sys.executable, script, *args], capture_output=True, text=True, env=env)
        result = run("--db", self.db, "--asset-id", "demo-1", "generate", "--count", "2")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("synthetic", result.stdout)
        self.assertIn("Pending: 2", run("--db", self.db, "inspect").stdout)
        self.assertNotEqual(run("--db", self.db, "generate", "--count", "0").returncode, 0)
        self.assertNotEqual(run("--db", self.db, "flush").returncode, 0)
        self.assertIn("FIELD_RELAY_TOKEN_FILE", run("--help").stdout)
        token_path = Path(self.temp.name) / "token.txt"
        token_path.write_text("secret-token\n", encoding="utf-8")
        token_path.chmod(0o600)
        with hub([(409, "match")]) as (_, url):
            result = run("--db", self.db, "--hub", url, "--token-file", str(token_path), "flush")
            self.assertEqual(result.returncode, 1)
            self.assertNotIn(url, result.stdout + result.stderr)
            self.assertNotIn("secret-token", result.stdout + result.stderr)
        self.assertEqual(edge.pending_count(self.conn), 2)
        token_path.write_bytes(b"private-token-\xff")
        result = run("--db", self.db, "--hub", "http://127.0.0.1:1", "--token-file", str(token_path), "flush")
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("private-token", result.stdout + result.stderr)
        self.assertEqual(edge.pending_count(self.conn), 2)


if __name__ == "__main__":
    unittest.main()
