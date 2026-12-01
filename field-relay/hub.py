"""Field Relay's telemetry-only HTTP hub (Python standard library only).

FIELD_RELAY_MAX_EVENTS defaults to 100000 (range 1..1000000) and
FIELD_RELAY_MAX_ASSETS to 1000 (range 1..10000). At capacity, new events
receive 507 with error event_capacity_reached or asset_capacity_reached;
replays and conflicts retain their normal 200/409 responses. No rows are
removed automatically. Sequence and integral data values in new requests are
restricted to JavaScript's safe integer range; pre-existing rows are unchanged.
Headers and POST bodies each have a 15-second absolute deadline, in addition
to the 10-second inactivity timeout. One shared token authorizes both reads
and writes; use an external TLS terminator and appropriate network policy.

Stop all hub instances before upgrading or editing the database. To reclaim
space manually, stop all hubs, back up the database, delete chosen observations,
and drop asset_inventory; on restart the hub atomically rebuilds its inventory
and counters. Deleting a record also forfeits replay deduplication for that
record. Direct database edits while hubs are running are unsupported.
"""
from __future__ import annotations

import base64
import hashlib
import hmac
import io
import ipaddress
import json
import math
import os
from pathlib import Path
import re
import select
import socket
import socketserver
import sqlite3
import sys
import threading
import time
from contextlib import closing
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlsplit
from uuid import UUID

MAX_BODY = 8192
MAX_THREADS = 32
SOCKET_TIMEOUT = 10
HEADER_DEADLINE_SECONDS = 15
BODY_DEADLINE_SECONDS = 15
MAX_SAFE_INTEGER = 2**53 - 1
DEFAULT_MAX_EVENTS = 100_000
DEFAULT_MAX_ASSETS = 1_000
FIELDS = {"event_id", "asset_id", "kind", "observed_at", "sequence", "data"}
ASSET_RE = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,39})\Z", re.ASCII)
TOKEN_RE = re.compile(r"[A-Za-z0-9._~+/-]+=*\Z", re.ASCII)
STATIC_DIR = Path(__file__).resolve().parent / "static"


def _host_spec(value: str) -> tuple[str, int | None]:
    """Parse an authority, rejecting URL syntax and ambiguous host names."""
    if not value or any(c.isspace() for c in value) or any(c in value for c in "/\\?#@,"):
        raise ValueError("invalid host")
    try:
        parsed = urlsplit("//" + value)
        host, port = parsed.hostname, parsed.port
    except ValueError as exc:
        raise ValueError("invalid host") from exc
    if not host or parsed.netloc != value or value.endswith(":"):
        raise ValueError("invalid host")
    try:
        host = str(ipaddress.ip_address(host))
    except ValueError:
        if len(host) > 253 or not all(re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", part, re.ASCII) for part in host.split(".")):
            raise ValueError("invalid host")
    return host, port


def _allowed_hosts(text: str) -> set[tuple[str, int | None]]:
    hosts = {_host_spec(item.strip()) for item in text.split(",") if item.strip()}
    if not hosts:
        raise ValueError("FIELD_RELAY_ALLOWED_HOSTS must not be empty")
    return hosts


def _read_token(path: str) -> bytes:
    if not path:
        raise ValueError("FIELD_RELAY_TOKEN_FILE is required")
    token_path = Path(path)
    if os.name == "posix" and token_path.stat().st_mode & 0o077:
        raise ValueError("token file must not be accessible by group or others")
    with token_path.open("rb") as file:
        raw = file.read(4097)
    if len(raw) > 4096:
        raise ValueError("invalid token file")
    # Permit one normal final line ending, not arbitrary surrounding whitespace.
    if raw.endswith(b"\r\n"):
        raw = raw[:-2]
    elif raw.endswith(b"\n"):
        raw = raw[:-1]
    try:
        token = raw.decode("ascii")
    except UnicodeDecodeError as exc:
        raise ValueError("invalid token file") from exc
    if len(token) < 32 or not TOKEN_RE.fullmatch(token):
        raise ValueError("token must be at least 32 ASCII Bearer-token characters")
    return raw


def _unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate key")
        result[key] = value
    return result


def _valid_text(value: str, max_length: int) -> bool:
    if len(value) > max_length:
        return False
    try:
        value.encode("utf-8")
    except UnicodeEncodeError:
        return False
    return True


def validate_observation(raw: bytes) -> tuple[dict, str, str, str]:
    """Return event, canonical JSON, normalized UUID key and UTC sort timestamp."""
    try:
        event = json.loads(raw.decode("utf-8"), object_pairs_hook=_unique_object,
                           parse_constant=lambda _: (_ for _ in ()).throw(ValueError("non-finite number")))
        if not isinstance(event, dict) or set(event) != FIELDS:
            raise ValueError("invalid schema")
        event_id = event["event_id"]
        if not isinstance(event_id, str) or len(event_id) > 45:
            raise ValueError("invalid event_id")
        event_key = str(UUID(event_id))
        if not isinstance(event["asset_id"], str) or not ASSET_RE.fullmatch(event["asset_id"]):
            raise ValueError("invalid asset_id")
        if not isinstance(event["kind"], str) or event["kind"] not in {"position", "heartbeat", "sensor"}:
            raise ValueError("invalid kind")
        observed = event["observed_at"]
        if not isinstance(observed, str) or len(observed) > 64 or "T" not in observed:
            raise ValueError("invalid observed_at")
        timestamp = datetime.fromisoformat(observed.replace("Z", "+00:00"))
        if timestamp.tzinfo is None or timestamp.utcoffset() is None:
            raise ValueError("timestamp must have a timezone")
        observed_utc = timestamp.astimezone(timezone.utc).isoformat(timespec="microseconds")
        sequence = event["sequence"]
        if type(sequence) is not int or not 0 <= sequence <= MAX_SAFE_INTEGER:
            raise ValueError("invalid sequence")
        data = event["data"]
        if not isinstance(data, dict) or not 1 <= len(data) <= 16:
            raise ValueError("invalid data")
        for key, value in data.items():
            if not key or not _valid_text(key, 64):
                raise ValueError("invalid data key")
            if value is None or type(value) is bool:
                continue
            if type(value) is int and abs(value) <= MAX_SAFE_INTEGER:
                continue
            # Floats with an integral value must not bypass the safe integer limit
            # by using JSON decimal/exponent notation.
            if (type(value) is float and math.isfinite(value)
                    and (not value.is_integer() or abs(value) <= MAX_SAFE_INTEGER)):
                continue
            if type(value) is str and _valid_text(value, 1024):
                continue
            raise ValueError("invalid data value")
        canonical = json.dumps(event, sort_keys=True, separators=(",", ":"), ensure_ascii=True, allow_nan=False)
        return event, canonical, event_key, observed_utc
    except (ValueError, TypeError, OverflowError, UnicodeError, RecursionError) as exc:
        raise ValueError("invalid observation") from exc


def _connect(db_path: str) -> sqlite3.Connection:
    conn = sqlite3.connect(db_path, timeout=10)
    conn.execute("PRAGMA busy_timeout = 10000")
    conn.execute("PRAGMA synchronous = FULL")
    return conn


def _init_db(db_path: str) -> None:
    if not db_path or db_path == ":memory:" or db_path.startswith("file:"):
        raise ValueError("FIELD_RELAY_DB must be a persistent filesystem path")
    with closing(_connect(db_path)) as conn, conn:
        if conn.execute("PRAGMA journal_mode = WAL").fetchone()[0].lower() != "wal":
            raise ValueError("SQLite WAL unavailable")
        conn.execute("BEGIN IMMEDIATE")
        conn.execute("""CREATE TABLE IF NOT EXISTS observations (
            id INTEGER PRIMARY KEY, event_id TEXT NOT NULL UNIQUE,
            asset_id TEXT NOT NULL, observed_utc TEXT NOT NULL,
            received_at TEXT NOT NULL, event_json TEXT NOT NULL
        )""")
        conn.execute("CREATE INDEX IF NOT EXISTS observations_asset_time ON observations (asset_id, observed_utc DESC, id DESC)")
        # Migrate pre-inventory databases once, in the same write transaction.
        existing = conn.execute("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'asset_inventory'").fetchone()
        conn.execute("""CREATE TABLE IF NOT EXISTS asset_inventory (
            asset_id TEXT PRIMARY KEY, latest_id INTEGER NOT NULL,
            observed_utc TEXT NOT NULL, last_received_at TEXT NOT NULL,
            event_count INTEGER NOT NULL
        )""")
        if not existing:
            conn.execute("""INSERT INTO asset_inventory
                (asset_id, latest_id, observed_utc, last_received_at, event_count)
                SELECT asset_id, id, observed_utc, last_received_at, event_count FROM (
                    SELECT id, asset_id, observed_utc,
                        MAX(received_at) OVER (PARTITION BY asset_id) AS last_received_at,
                        COUNT(*) OVER (PARTITION BY asset_id) AS event_count,
                        ROW_NUMBER() OVER (PARTITION BY asset_id ORDER BY observed_utc DESC, id DESC) AS rank
                    FROM observations
                ) WHERE rank = 1""")
        stats_exist = conn.execute("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'hub_stats'").fetchone()
        conn.execute("""CREATE TABLE IF NOT EXISTS hub_stats (
            id INTEGER PRIMARY KEY CHECK (id = 1),
            event_count INTEGER NOT NULL, asset_count INTEGER NOT NULL
        )""")
        if not stats_exist or not existing:
            conn.execute("DELETE FROM hub_stats")
            conn.execute("""INSERT INTO hub_stats (id, event_count, asset_count)
                SELECT 1, COALESCE(SUM(event_count), 0), COUNT(*) FROM asset_inventory""")


class HubServer(socketserver.ThreadingMixIn, HTTPServer):
    daemon_threads = False
    block_on_close = True
    request_queue_size = 32
    allow_reuse_address = True

    def __init__(self, address, db_path, token, allowed_hosts,
                 max_events=DEFAULT_MAX_EVENTS, max_assets=DEFAULT_MAX_ASSETS):
        self.db_path = db_path
        self.token = token
        self.allowed_hosts = allowed_hosts
        self.max_events = max_events
        self.max_assets = max_assets
        self.header_deadline_seconds = HEADER_DEADLINE_SECONDS
        self.body_deadline_seconds = BODY_DEADLINE_SECONDS
        self._slots = threading.BoundedSemaphore(MAX_THREADS)
        if ":" in address[0]:
            self.address_family = socket.AF_INET6
        super().__init__(address, HubHandler)

    def get_request(self):
        sock, address = super().get_request()
        sock.settimeout(SOCKET_TIMEOUT)
        return sock, address

    def process_request(self, request, client_address):
        if not self._slots.acquire(blocking=False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except BaseException:
            self._slots.release()
            raise

    def process_request_thread(self, request, client_address):
        try:
            super().process_request_thread(request, client_address)
        finally:
            self._slots.release()

    def handle_error(self, request, client_address):
        # Never emit request headers, query strings, bodies or tracebacks.
        pass


class _RequestReader(io.RawIOBase):
    """Poll reads so a timer's shutdown also wakes idle reads on Windows.

    SocketIO can stay in its own select() until its inactivity timeout even
    after another thread calls shutdown(). Polling bounds that shutdown delay
    without weakening the separate inactivity timeout or send timeout.
    """

    def __init__(self, connection, expired):
        super().__init__()
        self.connection = connection
        self.expired = expired
        self.last_data = time.monotonic()

    def readable(self):
        return True

    def readinto(self, buffer):
        while not self.expired.is_set():
            remaining = SOCKET_TIMEOUT - (time.monotonic() - self.last_data)
            if remaining <= 0:
                raise socket.timeout("request timed out")
            try:
                ready, _, _ = select.select([self.connection], [], [], min(remaining, 0.2))
                if not ready:
                    continue
                size = self.connection.recv_into(buffer)
            except (OSError, ValueError):
                if self.expired.is_set():
                    return 0
                raise
            if size:
                self.last_data = time.monotonic()
            return size
        return 0


class HubHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server_version = "FieldRelay"
    sys_version = ""

    def setup(self):
        super().setup()
        self.rfile.close()
        self._deadline_expired = threading.Event()
        self._deadline_lock = threading.Lock()
        self._active_deadline = None
        self.rfile = io.BufferedReader(_RequestReader(self.connection, self._deadline_expired))

    def _expire_socket(self, token):
        with self._deadline_lock:
            if self._active_deadline is not token:
                return
            self._active_deadline = None
            self._deadline_expired.set()
            try:
                self.connection.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

    def _start_deadline(self, seconds):
        token = object()
        timer = threading.Timer(seconds, self._expire_socket, args=(token,))
        timer.daemon = True
        with self._deadline_lock:
            self._active_deadline = token
        timer.start()
        return timer, token

    def _cancel_deadline(self, deadline):
        timer, token = deadline
        # A callback which has started but has not acquired the lock must not
        # terminate a connection after the next request stage begins.
        with self._deadline_lock:
            if self._active_deadline is token:
                self._active_deadline = None
        timer.cancel()

    def handle_one_request(self):
        # Covers the request line and all headers, even when bytes keep arriving.
        self._header_timer = self._start_deadline(self.server.header_deadline_seconds)
        try:
            super().handle_one_request()
        finally:
            self._cancel_deadline(self._header_timer)

    def parse_request(self):
        try:
            parsed = super().parse_request()
        finally:
            self._cancel_deadline(self._header_timer)
        if self._deadline_expired.is_set():
            self.close_connection = True
            return False
        return parsed

    def log_message(self, format, *args):
        pass

    def send_error(self, code, message=None, explain=None):
        # BaseHTTPRequestHandler can include untrusted request text in errors.
        self._json(code, {"error": "invalid_request"})

    def handle_expect_100(self):
        self._json(417, {"error": "expectation_failed"})
        return False

    def _headers(self, status, content_type, length, csp=None):
        self.close_connection = True
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(length))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy", csp or "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
        self.send_header("Connection", "close")
        self.end_headers()

    def _json(self, status, obj):
        payload = json.dumps(obj, ensure_ascii=True, separators=(",", ":"), allow_nan=False).encode("utf-8")
        self._headers(status, "application/json; charset=utf-8", len(payload))
        self.wfile.write(payload)

    def _check_host(self):
        values = self.headers.get_all("Host", [])
        if len(values) != 1:
            return False
        try:
            host, port = _host_spec(values[0])
        except ValueError:
            return False
        allowed = self.server.allowed_hosts
        return (host, None) in allowed or (host, port) in allowed

    def _authorize(self):
        values = self.headers.get_all("Authorization", [])
        if len(values) != 1:
            return False
        try:
            auth = values[0].encode("ascii")
        except UnicodeEncodeError:
            return False
        return auth.startswith(b"Bearer ") and hmac.compare_digest(auth[7:], self.server.token)

    def _same_origin(self):
        fetch_sites = self.headers.get_all("Sec-Fetch-Site", [])
        if len(fetch_sites) > 1 or (fetch_sites and fetch_sites[0].lower() not in ("same-origin", "none")):
            return False
        origins = self.headers.get_all("Origin", [])
        if not origins:
            return True  # non-browser clients
        if len(origins) != 1:
            return False
        try:
            origin = urlsplit(origins[0])
            if origin.scheme not in ("http", "https") or origin.path or origin.query or origin.fragment:
                return False
            origin_host, origin_port = _host_spec(origin.netloc)
            request_host, request_port = _host_spec(self.headers["Host"])
            # The backend does not trust proxy headers. Permit either scheme for
            # same-authority TLS termination, but never a different authority.
            default_port = 443 if origin.scheme == "https" else 80
            return origin_host == request_host and (origin_port or default_port) == (request_port or default_port)
        except ValueError:
            return False

    def _begin(self, auth=True):
        if not self._check_host():
            self._json(400, {"error": "invalid_request"})
            return False
        if auth and not self._authorize():
            self._json(401, {"error": "unauthorized"})
            return False
        return True

    def do_POST(self):
        if not self._begin():
            return
        if not self._same_origin():
            self._json(403, {"error": "forbidden"})
            return
        if self.path != "/api/v1/observations":
            self._json(404, {"error": "not_found"})
            return
        lengths = self.headers.get_all("Content-Length", [])
        types = self.headers.get_all("Content-Type", [])
        if (self.headers.get_all("Transfer-Encoding", []) or len(lengths) != 1
                or not re.fullmatch(r"[0-9]{1,5}", lengths[0], re.ASCII)
                or not 0 < int(lengths[0]) <= MAX_BODY or len(types) != 1
                or types[0].split(";", 1)[0].strip().lower() != "application/json"):
            self._json(400, {"error": "invalid_request"})
            return
        try:
            timer = self._start_deadline(self.server.body_deadline_seconds)
            try:
                body = self.rfile.read(int(lengths[0]))
            finally:
                self._cancel_deadline(timer)
            if self._deadline_expired.is_set():
                return
            if len(body) != int(lengths[0]):
                raise ValueError("short body")
            event, canonical, event_key, observed_utc = validate_observation(body)
        except (ValueError, TimeoutError, socket.timeout):
            self._json(400, {"error": "invalid_request"})
            return
        received_at = datetime.now(timezone.utc).isoformat(timespec="microseconds")
        try:
            with closing(_connect(self.server.db_path)) as conn, conn:
                conn.execute("BEGIN IMMEDIATE")
                prior = conn.execute("SELECT event_json FROM observations WHERE event_id = ?", (event_key,)).fetchone()
                if prior is not None:
                    if prior[0] == canonical:
                        status, response = 200, {"status": "duplicate", "event_id": event["event_id"]}
                    else:
                        status, response = 409, {"error": "event_id_conflict"}
                else:
                    stats = conn.execute("SELECT event_count, asset_count FROM hub_stats WHERE id = 1").fetchone()
                    if stats is None:
                        raise sqlite3.DatabaseError("missing inventory statistics")
                    asset_exists = conn.execute("SELECT 1 FROM asset_inventory WHERE asset_id = ?", (event["asset_id"],)).fetchone() is not None
                    if stats[0] >= self.server.max_events:
                        status, response = 507, {"error": "event_capacity_reached"}
                    elif not asset_exists and stats[1] >= self.server.max_assets:
                        status, response = 507, {"error": "asset_capacity_reached"}
                    else:
                        cursor = conn.execute("INSERT INTO observations (event_id, asset_id, observed_utc, received_at, event_json) VALUES (?, ?, ?, ?, ?)",
                                              (event_key, event["asset_id"], observed_utc, received_at, canonical))
                        conn.execute("""INSERT INTO asset_inventory
                            (asset_id, latest_id, observed_utc, last_received_at, event_count)
                            VALUES (?, ?, ?, ?, 1)
                            ON CONFLICT(asset_id) DO UPDATE SET
                                latest_id = CASE WHEN excluded.observed_utc >= asset_inventory.observed_utc
                                    THEN excluded.latest_id ELSE asset_inventory.latest_id END,
                                observed_utc = MAX(asset_inventory.observed_utc, excluded.observed_utc),
                                last_received_at = MAX(asset_inventory.last_received_at, excluded.last_received_at),
                                event_count = asset_inventory.event_count + 1""",
                                     (event["asset_id"], cursor.lastrowid, observed_utc, received_at))
                        conn.execute("UPDATE hub_stats SET event_count = event_count + 1, asset_count = asset_count + ? WHERE id = 1", (int(not asset_exists),))
                        status, response = 201, {"status": "accepted", "event_id": event["event_id"]}
            self._json(status, response)
        except sqlite3.Error:
            self._json(503, {"error": "storage_unavailable"})

    def do_GET(self):
        try:
            url = urlsplit(self.path)
        except ValueError:
            self._json(400, {"error": "invalid_request"})
            return
        public = url.path in ("/healthz", "/", "/assets/app.js")
        if not self._begin(auth=not public):
            return
        if url.path == "/healthz" and not url.query:
            self._json(200, {"status": "ok"})
        elif url.path in ("/", "/assets/app.js") and not url.query:
            self._static(url.path)
        elif url.path == "/api/v1/observations":
            try:
                query = parse_qs(url.query, keep_blank_values=True, strict_parsing=True, max_num_fields=1)
                if set(query) - {"limit"} or ("limit" in query and (len(query["limit"]) != 1 or not re.fullmatch(r"[0-9]{1,3}", query["limit"][0], re.ASCII))):
                    raise ValueError("invalid query")
                limit = int(query.get("limit", ["50"])[0])
                if not 1 <= limit <= 100:
                    raise ValueError("invalid limit")
            except ValueError:
                self._json(400, {"error": "invalid_request"})
                return
            try:
                with closing(_connect(self.server.db_path)) as conn, conn:
                    rows = conn.execute("SELECT event_json, received_at FROM observations ORDER BY id DESC LIMIT ?", (limit,)).fetchall()
                observations = []
                for event_json, received_at in rows:
                    event = json.loads(event_json)
                    event["received_at"] = received_at
                    observations.append(event)
                self._json(200, {"observations": observations})
            except sqlite3.Error:
                self._json(503, {"error": "storage_unavailable"})
        elif url.path == "/api/v1/assets" and not url.query:
            try:
                with closing(_connect(self.server.db_path)) as conn, conn:
                    rows = conn.execute("""SELECT a.asset_id, o.event_json, a.last_received_at, a.event_count
                        FROM asset_inventory AS a JOIN observations AS o ON o.id = a.latest_id
                        ORDER BY a.asset_id""").fetchall()
                assets = []
                for asset_id, event_json, last_received_at, event_count in rows:
                    event = json.loads(event_json)
                    assets.append({"asset_id": asset_id, "last_observed_at": event["observed_at"],
                                   "last_received_at": last_received_at, "event_count": event_count,
                                   "last_event_id": event["event_id"], "kind": event["kind"],
                                   "sequence": event["sequence"], "data": event["data"]})
                self._json(200, {"assets": assets})
            except sqlite3.Error:
                self._json(503, {"error": "storage_unavailable"})
        else:
            self._json(404, {"error": "not_found"})

    def _static(self, path):
        name = "index.html" if path == "/" else "app.js"
        try:
            body = (STATIC_DIR / name).read_bytes()
        except OSError:
            self._json(404, {"error": "not_found"})
            return
        hashes = []
        if name == "index.html":
            for script in re.findall(rb"<script\b[^>]*>(.*?)</script\s*>", body, re.IGNORECASE | re.DOTALL):
                # HTML parsing normalizes line endings before CSP hashes scripts.
                script = script.replace(b"\r\n", b"\n").replace(b"\r", b"\n")
                hashes.append("'sha256-" + base64.b64encode(hashlib.sha256(script).digest()).decode("ascii") + "'")
        csp = ("default-src 'none'; script-src 'self' " + " ".join(hashes) +
               "; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; "
               "base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
        content_type = "text/html; charset=utf-8" if name == "index.html" else "text/javascript; charset=utf-8"
        self._headers(200, content_type, len(body), csp)
        self.wfile.write(body)


def _quota_setting(value, name, default, maximum):
    if value is None:
        value = os.environ.get(name, str(default))
    if isinstance(value, str):
        if not re.fullmatch(r"[0-9]{1,7}", value, re.ASCII):
            raise ValueError(f"invalid {name}")
        value = int(value)
    if type(value) is not int or not 1 <= value <= maximum:
        raise ValueError(f"invalid {name}")
    return value


def create_server(bind=None, port=None, db_path=None, token_file=None, allowed_hosts=None,
                  max_events=None, max_assets=None):
    """Validate settings and return a bound server. Caller runs serve_forever/close."""
    bind = bind if bind is not None else os.environ.get("FIELD_RELAY_BIND", "127.0.0.1")
    if port is None:
        try:
            port = int(os.environ.get("FIELD_RELAY_PORT", "18081"))
        except ValueError as exc:
            raise ValueError("invalid FIELD_RELAY_PORT") from exc
    if type(port) is not int or not 0 <= port <= 65535:
        raise ValueError("invalid port")
    db_path = str(db_path if db_path is not None else os.environ.get("FIELD_RELAY_DB", "field-relay.db"))
    token_file = str(token_file if token_file is not None else os.environ.get("FIELD_RELAY_TOKEN_FILE", ""))
    host_text = allowed_hosts if allowed_hosts is not None else os.environ.get("FIELD_RELAY_ALLOWED_HOSTS", "localhost,127.0.0.1,[::1]")
    hosts = _allowed_hosts(host_text)
    max_events = _quota_setting(max_events, "FIELD_RELAY_MAX_EVENTS", DEFAULT_MAX_EVENTS, 1_000_000)
    max_assets = _quota_setting(max_assets, "FIELD_RELAY_MAX_ASSETS", DEFAULT_MAX_ASSETS, 10_000)
    token = _read_token(token_file)
    _init_db(db_path)
    return HubServer((bind, port), db_path, token, hosts, max_events, max_assets)


def main():
    try:
        server = create_server()
    except (OSError, ValueError, sqlite3.Error) as exc:
        # No exception detail: environment values and paths can be sensitive.
        print("Field Relay startup failed; check configuration, token file permissions and database access.", file=sys.stderr)
        return 1
    try:
        server.serve_forever(poll_interval=0.25)
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
