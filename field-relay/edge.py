"""Field Relay's store-and-forward telemetry edge and generic adapter (stdlib only)."""

from __future__ import annotations

import argparse
from contextlib import contextmanager
from datetime import datetime, timezone
import errno
import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import re
import sqlite3
import stat
import sys
from urllib.parse import urlsplit
import uuid


MAX_BATCH = 1000
MAX_RESPONSE = 16384
MAX_CAPTURE_INPUT = 8192
MAX_EVENT_BODY = 8192
MAX_SAFE_INTEGER = 2**53 - 1
ASSET_PATTERN = re.compile(r"[a-z0-9]+(?:-[a-z0-9]+)*\Z")
TOKEN_PATTERN = re.compile(r"[A-Za-z0-9._~+/-]+=*\Z")


def asset_id(value: str) -> str:
    if len(value) > 40 or not ASSET_PATTERN.fullmatch(value):
        raise ValueError("asset ID must be a lowercase alphanumeric slug of at most 40 characters")
    return value


def bounded_int(value: str) -> int:
    try:
        number = int(value)
    except ValueError as exc:
        raise argparse.ArgumentTypeError("must be an integer") from exc
    if not 1 <= number <= MAX_BATCH:
        raise argparse.ArgumentTypeError(f"must be between 1 and {MAX_BATCH}")
    return number


def bounded_timeout(value: str) -> float:
    try:
        number = float(value)
    except ValueError as exc:
        raise argparse.ArgumentTypeError("must be a number") from exc
    if not 0 < number <= 30:
        raise argparse.ArgumentTypeError("must be greater than 0 and at most 30 seconds")
    return number


def hub_origin(value: str) -> tuple[str, str, int | None]:
    """Accept an explicitly trusted HTTP(S) origin, not a URL with credentials or a path."""
    try:
        parts = urlsplit(value)
        port = parts.port
        hostname = parts.hostname
        if (parts.scheme not in ("http", "https") or not hostname
                or parts.username is not None or parts.password is not None
                or parts.path not in ("", "/") or parts.query or parts.fragment
                or any(c.isspace() or ord(c) < 32 for c in value)):
            raise ValueError
        return parts.scheme, hostname, port
    except ValueError as exc:
        raise ValueError("hub must be an HTTP(S) origin without credentials, path, query, or fragment") from exc


def read_token(path: str) -> str:
    # Check the opened file itself, avoiding a stat/open race. On POSIX,
    # O_NONBLOCK prevents opening a FIFO from hanging before the type check.
    fd = os.open(path, os.O_RDONLY | getattr(os, "O_NONBLOCK", 0))
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode):
            raise ValueError("token must be stored in a regular file")
        if os.name == "posix" and info.st_mode & 0o077:
            raise ValueError("token file must not be accessible by group or others")
        with os.fdopen(fd, "rb") as token_file:
            fd = -1
            raw = token_file.read(4097)
    finally:
        if fd != -1:
            os.close(fd)
    if len(raw) > 4096:
        raise ValueError("token file must contain a nonempty single-line bearer token")
    if raw.endswith(b"\r\n"):
        raw = raw[:-2]
    elif raw.endswith(b"\n"):
        raw = raw[:-1]
    try:
        token = raw.decode("ascii")
    except UnicodeDecodeError:
        raise ValueError("token file must contain a nonempty single-line bearer token") from None
    if not TOKEN_PATTERN.fullmatch(token):
        raise ValueError("token file must contain a nonempty single-line bearer token")
    return token


def open_queue(path: str | Path) -> sqlite3.Connection:
    """Create a private local file if needed; never interpret the path as a SQLite URI."""
    path = os.fspath(path)
    if not path or path == ":memory:" or path.startswith("file:"):
        raise ValueError("database must be a local file path")
    # Reject symlinks and non-regular files; create with private permissions on POSIX.
    try:
        flags = os.O_CREAT | os.O_EXCL | os.O_WRONLY
        if hasattr(os, "O_NOFOLLOW"):
            flags |= os.O_NOFOLLOW
        fd = os.open(path, flags, 0o600)
    except FileExistsError:
        info = os.lstat(path)
        if not stat.S_ISREG(info.st_mode):
            raise ValueError("database must be a regular file, not a link")
    else:
        os.close(fd)
    if os.name == "posix":
        os.chmod(path, 0o600)
    connection = sqlite3.connect(path, timeout=10, isolation_level=None)
    try:
        connection.execute("PRAGMA busy_timeout=10000")
        connection.execute("PRAGMA synchronous=FULL")
        connection.execute("PRAGMA journal_mode=DELETE")
        connection.execute("BEGIN IMMEDIATE")
        connection.execute("CREATE TABLE IF NOT EXISTS asset_sequence (asset_id TEXT PRIMARY KEY, next_sequence INTEGER NOT NULL)")
        connection.execute("CREATE TABLE IF NOT EXISTS queue (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL UNIQUE, payload TEXT NOT NULL)")
        connection.execute("COMMIT")
    except Exception:
        connection.close()
        raise
    return connection


def simulated_data(sequence: int, asset: str) -> tuple[str, dict]:
    """Generate bounded, repeatable example measurements, never real telemetry."""
    kind = ("heartbeat", "position", "sensor")[sequence % 3]
    if kind == "heartbeat":
        return kind, {"source": "synthetic", "state": "simulated"}
    if kind == "position":
        digest = hashlib.sha256(asset.encode("ascii")).digest()
        lat_offset = int.from_bytes(digest[:4], "big") % 1000
        lon_offset = int.from_bytes(digest[4:8], "big") % 1000
        return kind, {"source": "synthetic", "latitude": 40.0 + lat_offset / 10000 + (sequence % 100) / 100000,
                      "longitude": -105.0 + lon_offset / 10000}
    return kind, {"source": "synthetic", "temperature_c": 20 + (sequence % 10)}


def parse_capture(raw: bytes) -> tuple[str, dict, str]:
    """Validate a bounded adapter object and normalize its timestamp to UTC."""
    try:
        if not raw or len(raw) > MAX_CAPTURE_INPUT:
            raise ValueError
        obj = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_object,
                         parse_constant=reject_json_constant)
        if not isinstance(obj, dict) or not {"kind", "data"} <= obj.keys() or set(obj) - {"kind", "data", "observed_at"}:
            raise ValueError
        kind, data = obj["kind"], obj["data"]
        if not isinstance(kind, str) or kind not in ("position", "heartbeat", "sensor"):
            raise ValueError
        if not isinstance(data, dict) or not 1 <= len(data) <= 16:
            raise ValueError
        for key, value in data.items():
            if not key or len(key) > 64:
                raise ValueError
            key.encode("utf-8")
            if value is None or type(value) is bool:
                continue
            if type(value) is int and abs(value) <= MAX_SAFE_INTEGER:
                continue
            if (type(value) is float and math.isfinite(value)
                    and (not value.is_integer() or abs(value) <= MAX_SAFE_INTEGER)):
                continue
            if type(value) is str and len(value) <= 1024:
                value.encode("utf-8")  # Reject unpaired Unicode surrogates.
                continue
            raise ValueError
        if "observed_at" in obj:
            observed = obj["observed_at"]
            if not isinstance(observed, str) or len(observed) > 64 or "T" not in observed:
                raise ValueError
            timestamp = datetime.fromisoformat(observed.replace("Z", "+00:00"))
            if timestamp.tzinfo is None or timestamp.utcoffset() is None:
                raise ValueError
            timestamp = timestamp.astimezone(timezone.utc)
        else:
            timestamp = datetime.now(timezone.utc)
        return kind, data, timestamp.isoformat(timespec="microseconds")
    except (ValueError, TypeError, OverflowError, UnicodeError, RecursionError):
        # Do not echo untrusted JSON or its contents in CLI errors.
        raise ValueError("invalid capture input") from None


def reject_json_constant(_value: str):
    raise ValueError("non-finite JSON number")


def enqueue(connection: sqlite3.Connection, asset: str, count: int, make_observation) -> int:
    """Commit observations and their per-asset sequence as one transaction."""
    asset_id(asset)
    if not 1 <= count <= MAX_BATCH:
        raise ValueError("invalid batch size")
    connection.execute("BEGIN IMMEDIATE")
    try:
        row = connection.execute("SELECT next_sequence FROM asset_sequence WHERE asset_id = ?", (asset,)).fetchone()
        start = row[0] if row else 0
        if type(start) is not int or start < 0 or start + count - 1 > MAX_SAFE_INTEGER:
            raise ValueError("asset sequence invalid or exhausted")
        for sequence in range(start, start + count):
            kind, data, observed_at = make_observation(sequence)
            event = {
                "event_id": str(uuid.uuid4()),
                "asset_id": asset,
                "kind": kind,
                "observed_at": observed_at,
                "sequence": sequence,
                "data": data,
            }
            payload = json.dumps(event, separators=(",", ":"), allow_nan=False)
            if len(payload.encode("utf-8")) > MAX_EVENT_BODY:
                raise ValueError("observation exceeds hub size limit")
            connection.execute("INSERT INTO queue (event_id, payload) VALUES (?, ?)",
                               (event["event_id"], payload))
        connection.execute("INSERT INTO asset_sequence (asset_id, next_sequence) VALUES (?, ?) "
                           "ON CONFLICT(asset_id) DO UPDATE SET next_sequence=excluded.next_sequence",
                           (asset, start + count))
        connection.execute("COMMIT")
    except BaseException:
        connection.execute("ROLLBACK")
        raise
    return count


def generate(connection: sqlite3.Connection, asset: str, count: int) -> int:
    def make_observation(sequence):
        kind, data = simulated_data(sequence, asset)
        return kind, data, datetime.now(timezone.utc).isoformat()
    return enqueue(connection, asset, count, make_observation)


def _enqueue_capture(connection: sqlite3.Connection, asset: str, observation: tuple[str, dict, str]) -> int:
    return enqueue(connection, asset, 1, lambda _sequence: observation)


def capture(connection: sqlite3.Connection, asset: str, raw: bytes) -> int:
    return _enqueue_capture(connection, asset, parse_capture(raw))


def pending_count(connection: sqlite3.Connection) -> int:
    return connection.execute("SELECT COUNT(*) FROM queue").fetchone()[0]


def unique_object(pairs: list[tuple[str, object]]) -> dict:
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate JSON key")
        result[key] = value
    return result


def post_event(origin: tuple[str, str, int | None], token: str, payload: str,
               event_id: str, timeout: float) -> bool:
    """Direct connection: no environment proxy, automatic redirect, or implicit retries."""
    scheme, hostname, port = origin
    cls = http.client.HTTPSConnection if scheme == "https" else http.client.HTTPConnection
    client = cls(hostname, port=port, timeout=timeout)
    try:
        client.request("POST", "/api/v1/observations", body=payload.encode("utf-8"),
                       headers={"Content-Type": "application/json", "Accept": "application/json",
                                "Authorization": "Bearer " + token})
        response = client.getresponse()
        if response.status not in (200, 201):
            return False
        # Reject ambiguous framing and incomplete bodies, not just valid JSON
        # found in a prematurely closed or oversized response.
        lengths = response.headers.get_all("Content-Length", [])
        encodings = response.headers.get_all("Transfer-Encoding", [])
        if (len(lengths) > 1 or len(encodings) > 1 or (lengths and encodings)
                or (encodings and encodings[0].strip().lower() != "chunked")
                or (lengths and (not re.fullmatch(r"[0-9]+", lengths[0]) or response.length is None))):
            return False
        expected_length = response.length
        if expected_length is not None and expected_length > MAX_RESPONSE:
            return False
        body = response.read(MAX_RESPONSE + 1)
        if len(body) > MAX_RESPONSE or (expected_length is not None and len(body) != expected_length):
            return False
        try:
            result = json.loads(body, object_pairs_hook=unique_object)
        except (ValueError, UnicodeDecodeError, RecursionError):
            return False
        expected_status = "accepted" if response.status == 201 else "duplicate"
        return (isinstance(result, dict) and result.get("event_id") == event_id
                and result.get("status") == expected_status)
    except (OSError, http.client.HTTPException, ValueError, UnicodeError):
        return False
    finally:
        client.close()


@contextmanager
def flusher_lock(connection: sqlite3.Connection):
    """Serialize compliant flushers with a persistent, OS-locked sidecar file.

    The file is intentionally never unlinked: replacing it could split the lock.
    The database directory must be private and reside on a local filesystem.
    """
    db_path = next((row[2] for row in connection.execute("PRAGMA database_list") if row[1] == "main"), "")
    if not db_path:
        raise ValueError("flush requires a persistent local database")
    path = db_path + ".flush.lock"
    flags = os.O_CREAT | os.O_RDWR | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_BINARY", 0)
    fd = os.open(path, flags, 0o600)
    locked = False
    try:
        info = os.fstat(fd)
        path_info = os.lstat(path)
        if (not stat.S_ISREG(info.st_mode) or not stat.S_ISREG(path_info.st_mode)
                or not os.path.samestat(info, path_info) or info.st_nlink != 1):
            raise ValueError("flush lock must be a regular file in a protected directory")
        if os.name == "posix":
            os.fchmod(fd, 0o600)
        # Windows permits locking the first byte even in an empty file.
        os.lseek(fd, 0, os.SEEK_SET)
        try:
            if os.name == "nt":
                import msvcrt
                msvcrt.locking(fd, msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            locked = True
        except OSError as exc:
            if exc.errno not in (errno.EACCES, errno.EAGAIN, errno.EDEADLK) and getattr(exc, "winerror", None) not in (33, 36):
                raise
        yield locked
    finally:
        if locked:
            try:
                if os.name == "nt":
                    os.lseek(fd, 0, os.SEEK_SET)
                    msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
                else:
                    fcntl.flock(fd, fcntl.LOCK_UN)
            finally:
                os.close(fd)
        else:
            os.close(fd)


def flush(connection: sqlite3.Connection, hub: str, token: str, limit: int = 100,
          timeout: float = 5.0) -> tuple[int, bool]:
    """Deliver a bounded FIFO batch without holding SQLite locks over I/O.

    A separate OS lock serializes edge flushers; generators remain free to write.
    A crash after hub acceptance leaves a safe retry of the same event ID.
    """
    origin = hub_origin(hub)
    if not TOKEN_PATTERN.fullmatch(token):
        raise ValueError("invalid bearer token")
    if not 1 <= limit <= MAX_BATCH or not 0 < timeout <= 30:
        raise ValueError("invalid flush limit or timeout")
    acknowledged = 0
    with flusher_lock(connection) as acquired:
        if not acquired:
            return 0, False
        for _ in range(limit):
            row = connection.execute("SELECT id, event_id, payload FROM queue ORDER BY id LIMIT 1").fetchone()
            if row is None:
                break
            row_id, event_id, payload = row
            if not post_event(origin, token, payload, event_id, timeout):
                return acknowledged, False
            connection.execute("BEGIN IMMEDIATE")
            try:
                deleted = connection.execute("DELETE FROM queue WHERE id = ? AND event_id = ? AND payload = ?",
                                             (row_id, event_id, payload)).rowcount
                connection.execute("COMMIT")
            except BaseException:
                connection.execute("ROLLBACK")
                raise
            if deleted != 1:
                return acknowledged, False
            acknowledged += 1
    return acknowledged, True


def parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Field Relay: durable offline queue for synthetic or trusted adapter telemetry; one-shot upload.",
        epilog="Environment defaults: FIELD_RELAY_DB, FIELD_RELAY_ASSET_ID, FIELD_RELAY_HUB, FIELD_RELAY_TOKEN_FILE. "
               "CLI options override environment values. Put global options before the subcommand. "
               "Use HTTPS for non-local networks; hub URL is operator-trusted. "
               "Protect the database directory and token file with OS permissions; Windows uses inherited ACLs. "
               "On POSIX, the token file must not be accessible by group or others. "
               "Use a local filesystem; the persistent .flush.lock sidecar coordinates edge flushers. "
               "Do not remove or replace the lock file while an edge process is running.")
    p.add_argument("--db", default=os.getenv("FIELD_RELAY_DB", "field-relay-edge.db"), help="local SQLite file (default: field-relay-edge.db; keep separate from hub)")
    p.add_argument("--asset-id", default=os.getenv("FIELD_RELAY_ASSET_ID", "sim-vehicle-1"), help="lowercase slug for generated data (max 40)")
    p.add_argument("--hub", default=os.getenv("FIELD_RELAY_HUB"), help="trusted HTTP(S) hub origin; required for flush")
    p.add_argument("--token-file", default=os.getenv("FIELD_RELAY_TOKEN_FILE"), help="file containing bearer token; required for flush")
    sub = p.add_subparsers(dest="command", required=True)
    gen = sub.add_parser("generate", help="enqueue synthetic observations")
    gen.add_argument("--count", type=bounded_int, default=3, help=f"number to create, 1-{MAX_BATCH} (default: 3)")
    sub.add_parser("capture", help="queue one trusted JSON adapter observation from stdin",
                   description="Read one UTF-8 JSON object from stdin until EOF (maximum 8192 bytes). "
                               "Required: kind (position, heartbeat, sensor) and data; optional: timezone-aware "
                               "observed_at, normalized to UTC. No other fields are accepted. Data has 1-16 scalar "
                               "values (null, boolean, finite number or string up to 1024 characters); integers "
                               "must be JavaScript-safe. The encoded event must also fit 8192 bytes. "
                               "The configured asset ID, event ID and sequence are assigned locally. "
                               "This generic interface does not connect to a device.")
    upload = sub.add_parser("flush", help="send a FIFO batch once, stopping on any unverified response")
    upload.add_argument("--limit", type=bounded_int, default=100, help=f"maximum events, 1-{MAX_BATCH} (default: 100)")
    upload.add_argument("--timeout", type=bounded_timeout, default=5.0, help="socket operation timeout in seconds, >0 and <=30 (default: 5; not a total deadline)")
    sub.add_parser("status", aliases=["inspect"], help="show pending event count")
    return p


def main(argv: list[str] | None = None) -> int:
    p = parser()
    args = p.parse_args(argv)
    try:
        if args.command in ("generate", "capture"):
            asset_id(args.asset_id)
        if args.command == "capture":
            observation = parse_capture(sys.stdin.buffer.read(MAX_CAPTURE_INPUT + 1))
        if args.command == "flush":
            if not args.hub or not args.token_file:
                raise ValueError("flush requires --hub and --token-file")
            hub_origin(args.hub)
            token = read_token(args.token_file)
        connection = open_queue(args.db)
        try:
            if args.command == "generate":
                count = generate(connection, args.asset_id, args.count)
                print(f"Queued {count} synthetic observation(s); pending: {pending_count(connection)}")
            elif args.command == "capture":
                _enqueue_capture(connection, args.asset_id, observation)
                print(f"Queued 1 adapter observation; pending: {pending_count(connection)}")
            elif args.command == "flush":
                count, success = flush(connection, args.hub, token, args.limit, args.timeout)
                print(f"Acknowledged: {count}; pending: {pending_count(connection)}")
                if not success:
                    print("Delivery stopped; unacknowledged observations remain queued.", file=sys.stderr)
                    return 1
            else:
                print(f"Pending: {pending_count(connection)}")
        finally:
            connection.close()
    except (OSError, sqlite3.Error, UnicodeError):
        # Exceptions can include file paths or secret bytes; never print them.
        print("Error: could not access the local queue or token file.", file=sys.stderr)
        return 1
    except ValueError as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 2
    except KeyboardInterrupt:
        print("Interrupted; unacknowledged observations remain queued.", file=sys.stderr)
        return 130
    return 0


if __name__ == "__main__":
    sys.exit(main())
