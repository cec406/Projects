"""Superlab: a small, configuration-driven HTTP service dashboard."""

import concurrent.futures
import datetime
import html
import http.client
import http.server
import ipaddress
import json
import math
import os
import re
import socket
import socketserver
import ssl
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

MAX_SERVICES = 32
MAX_WORKERS = 8
MAX_CONFIG_BYTES = 256 * 1024
MAX_CONNECTIONS = 24
MAX_SNAPSHOTS = 2
HEADER_TIMEOUT = 3
PROBE_HEADER = "X-Superlab-Probe"
DEFAULT_CONFIG = Path(__file__).with_name("config.example.json")
ID_RE = re.compile(r"[a-z0-9][a-z0-9-]{0,39}\Z")
CATEGORY_RE = re.compile(r"[a-z0-9][a-z0-9-]{0,31}\Z")
PATH_RE = re.compile(r"[A-Za-z0-9._~!$&'()*+,;=:@%/-]*\Z")


class ConfigError(ValueError):
    pass


def _unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ConfigError("Duplicate JSON key")
        result[key] = value
    return result


def validate_url(value, label):
    # Only absolute HTTP(S) URLs, with no credentials, query or fragment. A
    # configuration file is trusted to select destinations; clients cannot.
    if not isinstance(value, str) or not value or len(value) > 2048:
        raise ConfigError(f"{label} must be an HTTP(S) URL")
    if not value.isascii() or any(ord(c) <= 32 or ord(c) == 127 for c in value):
        raise ConfigError(f"{label} must contain only non-space ASCII characters")
    if any(c in value for c in "\\?#"):
        raise ConfigError(f"{label} cannot contain a query, fragment or backslash")
    try:
        url = urllib.parse.urlsplit(value)
        host = url.hostname
        port = url.port
    except ValueError as exc:
        raise ConfigError(f"{label} has an invalid host or port") from exc
    if (url.scheme not in ("http", "https") or not url.netloc or not host
            or url.username is not None or url.password is not None
            or (port is not None and not 1 <= port <= 65535)
            or not PATH_RE.fullmatch(url.path)):
        raise ConfigError(f"{label} must be an absolute HTTP(S) URL without credentials")
    try:
        ipaddress.ip_address(host)
    except ValueError:
        labels = host.split(".")
        if (len(host) > 253 or any(not re.fullmatch(r"[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?", part)
                                   for part in labels)):
            raise ConfigError(f"{label} has an invalid hostname")
    # urlsplit tolerates garbage after a bracketed IPv6 host; do not.
    if url.netloc.startswith("["):
        close = url.netloc.find("]")
        authority_tail = url.netloc[close + 1:]
        if close < 0 or (authority_tail and not re.fullmatch(r":[0-9]+", authority_tail)):
            raise ConfigError(f"{label} has an invalid authority")
    elif not re.fullmatch(r"[A-Za-z0-9.-]+(?::[0-9]+)?", url.netloc):
        raise ConfigError(f"{label} has an invalid authority")
    return value


def load_config(path):
    try:
        with open(path, "rb") as stream:
            data = stream.read(MAX_CONFIG_BYTES + 1)
    except OSError as exc:
        raise ConfigError("Cannot read configuration file") from exc
    if len(data) > MAX_CONFIG_BYTES:
        raise ConfigError("Configuration file is too large")
    try:
        config = json.loads(data.decode("utf-8"), object_pairs_hook=_unique_object,
                            parse_constant=lambda _: (_ for _ in ()).throw(ConfigError("Invalid JSON number")))
    except ConfigError:
        raise
    except (UnicodeError, ValueError, RecursionError) as exc:
        raise ConfigError("Configuration must be valid UTF-8 JSON") from exc
    if not isinstance(config, dict) or set(config) - {"services", "timeout_seconds"}:
        raise ConfigError("Configuration must contain only services and timeout_seconds")
    timeout = config.get("timeout_seconds", 2)
    if isinstance(timeout, bool) or not isinstance(timeout, (int, float)) or not 0.1 <= timeout <= 10 or not math.isfinite(timeout):
        raise ConfigError("timeout_seconds must be between 0.1 and 10")
    services = config.get("services")
    if not isinstance(services, list) or len(services) > MAX_SERVICES:
        raise ConfigError(f"services must be a list of at most {MAX_SERVICES} entries")
    seen = set()
    validated = []
    for index, item in enumerate(services):
        label = f"services[{index}]"
        if not isinstance(item, dict) or set(item) - {"id", "name", "health_url", "link_url", "category", "expected_status"}:
            raise ConfigError(f"{label} has invalid fields")
        service_id = item.get("id")
        name = item.get("name")
        if not isinstance(service_id, str) or not ID_RE.fullmatch(service_id) or service_id in seen:
            raise ConfigError(f"{label}.id must be a unique lowercase slug")
        if (not isinstance(name, str) or not name.strip() or len(name) > 100
                or any(ord(c) < 32 or ord(c) == 127 for c in name)):
            raise ConfigError(f"{label}.name must be non-empty text of at most 100 characters")
        category = item.get("category", "general")
        if not isinstance(category, str) or not CATEGORY_RE.fullmatch(category):
            raise ConfigError(f"{label}.category must be a lowercase slug of at most 32 characters")
        service = {"id": service_id, "name": name, "category": category,
                   "health_url": validate_url(item.get("health_url"), f"{label}.health_url")}
        if "link_url" in item:
            service["link_url"] = validate_url(item["link_url"], f"{label}.link_url")
        if "expected_status" in item:
            expected = item["expected_status"]
            if (not isinstance(expected, list) or not 1 <= len(expected) <= 10
                    or any(isinstance(code, bool) or not isinstance(code, int) or not 100 <= code <= 599
                           for code in expected)
                    or len(set(expected)) != len(expected)):
                raise ConfigError(f"{label}.expected_status must be 1 to 10 unique integer status codes (100-599)")
            service["expected_status"] = list(expected)
        seen.add(service_id)
        validated.append(service)
    return {"timeout_seconds": float(timeout), "services": validated}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def parse_cert_days_remaining(not_after, now=None):
    """Parse an X.509 SSL notAfter timestamp and return whole days remaining."""
    if not isinstance(not_after, str) or not not_after:
        return None
    try:
        expires_ts = ssl.cert_time_to_seconds(not_after)
    except ValueError:
        return None
    if now is None:
        now_ts = time.time()
    elif isinstance(now, datetime.datetime):
        now_ts = now.timestamp()
    else:
        now_ts = float(now)
    return math.floor((expires_ts - now_ts) / 86400)


class CertCaptureHTTPSConnection(http.client.HTTPSConnection):
    def __init__(self, *args, cert_holder=None, **kwargs):
        super().__init__(*args, **kwargs)
        self._cert_holder = cert_holder

    def connect(self):
        super().connect()
        if self._cert_holder is not None and self.sock is not None:
            try:
                self._cert_holder["cert"] = self.sock.getpeercert()
            except OSError:
                pass


class CertCaptureHTTPSHandler(urllib.request.HTTPSHandler):
    def __init__(self, cert_holder):
        super().__init__(context=ssl.create_default_context())
        self._cert_holder = cert_holder

    def https_open(self, req):
        return self.do_open(
            lambda host, **kwargs: CertCaptureHTTPSConnection(host, cert_holder=self._cert_holder, **kwargs),
            req,
            context=self._context,
        )


def _is_expected_status(code, expected):
    if expected is None:
        return 200 <= code < 300
    return code in expected


def check_service(service, timeout):
    started = time.monotonic()
    status, http_status = "unreachable", None
    expected = service.get("expected_status")
    cert_holder = {}
    # Do not use ambient proxy settings or follow redirects to unconfigured URLs.
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        NoRedirect(),
        CertCaptureHTTPSHandler(cert_holder),
    )
    request = urllib.request.Request(service["health_url"],
                                     headers={"User-Agent": "Superlab/1.0", PROBE_HEADER: "1"}, method="GET")
    try:
        with opener.open(request, timeout=timeout) as response:
            http_status = response.status
            status = "up" if _is_expected_status(http_status, expected) else "http_error"
    except urllib.error.HTTPError as exc:
        http_status = exc.code
        status = "up" if _is_expected_status(http_status, expected) else "http_error"
        exc.close()
    except (TimeoutError, socket.timeout):
        status = "timeout"
    except urllib.error.URLError as exc:
        status = "timeout" if isinstance(exc.reason, (TimeoutError, socket.timeout)) else "unreachable"
    except (OSError, ValueError, http.client.HTTPException):
        status = "unreachable"
    tls_days = None
    cert = cert_holder.get("cert")
    if isinstance(cert, dict):
        tls_days = parse_cert_days_remaining(cert.get("notAfter"))
    result = {"id": service["id"], "name": service["name"], "category": service.get("category", "general"),
              "status": status, "http_status": http_status,
              "elapsed_ms": round((time.monotonic() - started) * 1000)}
    if tls_days is not None:
        result["tls_days_remaining"] = tls_days
    if "link_url" in service:
        result["link_url"] = service["link_url"]
    return result


def collect_status(config):
    checked_at = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
    services = config["services"]
    if services:
        with concurrent.futures.ThreadPoolExecutor(max_workers=min(MAX_WORKERS, len(services))) as pool:
            results = list(pool.map(lambda item: check_service(item, config["timeout_seconds"]), services))
    else:
        results = []
    return {"checked_at": checked_at, "services": results}


def escape_prom_label(value):
    return str(value).replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n")


def render_metrics(snapshot):
    services = snapshot["services"]
    lines = [
        "# HELP superlab_configured_services Number of configured services.",
        "# TYPE superlab_configured_services gauge",
        f"superlab_configured_services {len(services)}",
        "# HELP superlab_service_up Whether the service health check matched expected HTTP status (1=up, 0=down).",
        "# TYPE superlab_service_up gauge",
    ]

    def labels_for(item):
        return (f'id="{escape_prom_label(item["id"])}",'
                f'name="{escape_prom_label(item["name"])}",'
                f'category="{escape_prom_label(item.get("category", "general"))}"')

    for item in services:
        up_val = 1 if item["status"] == "up" else 0
        lines.append(f'superlab_service_up{{{labels_for(item)}}} {up_val}')
    lines.extend([
        "# HELP superlab_service_latency_ms Health check elapsed duration in milliseconds.",
        "# TYPE superlab_service_latency_ms gauge",
    ])
    for item in services:
        lines.append(f'superlab_service_latency_ms{{{labels_for(item)}}} {item["elapsed_ms"]}')
    lines.extend([
        "# HELP superlab_service_http_status HTTP status code returned by the health endpoint.",
        "# TYPE superlab_service_http_status gauge",
    ])
    for item in services:
        if item.get("http_status") is not None:
            lines.append(f'superlab_service_http_status{{{labels_for(item)}}} {item["http_status"]}')
    lines.extend([
        "# HELP superlab_service_tls_days_remaining Whole days remaining until peer TLS certificate expiry.",
        "# TYPE superlab_service_tls_days_remaining gauge",
    ])
    for item in services:
        if item.get("tls_days_remaining") is not None:
            lines.append(f'superlab_service_tls_days_remaining{{{labels_for(item)}}} {item["tls_days_remaining"]}')
    return "\n".join(lines) + "\n"


CSS = """
:root{color-scheme:dark;font-family:system-ui,-apple-system,Segoe UI,sans-serif;background:#0b1019;color:#e6edf6}
*{box-sizing:border-box}body{margin:0}a{color:inherit}.shell{max-width:1100px;margin:auto;padding:40px 24px 72px}
header{display:flex;justify-content:space-between;align-items:center;gap:20px;border-bottom:1px solid #253044;padding-bottom:25px}
.brand{display:flex;align-items:center;gap:12px;font-weight:750;letter-spacing:.05em}.mark{display:grid;place-items:center;background:#63dec0;color:#0b201d;width:35px;height:35px;border-radius:10px;font-size:17px}
.pill,.eyebrow{font-size:11px;letter-spacing:.13em;text-transform:uppercase;font-weight:700}.pill{color:#a5b4c8;border:1px solid #2a384d;padding:7px 10px;border-radius:20px}.eyebrow{color:#63dec0}
h1{font-size:clamp(30px,5vw,46px);line-height:1.1;letter-spacing:-.04em;margin:14px 0 10px}.sub,.muted{color:#98a7ba}.sub{font-size:15px;line-height:1.6;margin:0;max-width:640px}
.hero{display:flex;justify-content:space-between;align-items:end;gap:24px;margin:48px 0 32px}.button{display:inline-flex;border:1px solid #354359;background:#182334;border-radius:9px;padding:10px 15px;text-decoration:none;font-size:13px;font-weight:650;white-space:nowrap}.button:hover{background:#223149}
.stats{display:grid;grid-template-columns:repeat(3,1fr);gap:12px;margin-bottom:42px}.stat,.card,.empty{background:#111a27;border:1px solid #253247;border-radius:12px}.stat{padding:19px 20px}.stat .label{font-size:12px;color:#99a9bd}.number{font-size:28px;font-weight:700;margin-top:7px;letter-spacing:-.03em}.good{color:#63dec0}.attention{color:#ffc279}
.section{display:flex;align-items:baseline;justify-content:space-between;gap:12px;margin-bottom:16px}.section h2{font-size:18px;margin:0}.section span{font-size:12px;color:#93a4ba}.cat-group{margin-bottom:26px}.cat-header{display:flex;align-items:center;justify-content:space-between;margin:0 0 12px}.cat-title{font-size:12px;letter-spacing:.1em;text-transform:uppercase;color:#8fa3bc;font-weight:700}.cat-count{font-size:12px;color:#7f91a8;font-family:monospace}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,300px),1fr));gap:12px}.card{padding:20px;min-height:170px;display:flex;flex-direction:column;gap:16px}.card-top{display:flex;justify-content:space-between;gap:12px;align-items:start}.card h3{font-size:16px;overflow-wrap:anywhere;margin:0 0 6px}.meta-row{display:flex;flex-wrap:wrap;align-items:center;gap:6px}.id{font-family:monospace;color:#8496ad;font-size:12px;overflow-wrap:anywhere}.cat-badge{font-size:10px;letter-spacing:.08em;text-transform:uppercase;font-weight:700;color:#9cb0c8;background:#192538;border:1px solid #2a3a52;border-radius:6px;padding:2px 6px}.badge{font-size:11px;font-weight:700;white-space:nowrap;border-radius:20px;padding:6px 9px;background:#332a22;color:#ffc279}.badge.up{background:#16352f;color:#63dec0}.badge:before{content:'●';font-size:8px;margin-right:6px}.detail{color:#a7b5c7;font-size:13px;line-height:1.5;margin:0}.card-footer{margin-top:auto;border-top:1px solid #253247;padding-top:13px;font-size:12px;color:#91a3b8;display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap}.footer-meta{display:flex;align-items:center;gap:8px}.tls{font-family:monospace;font-size:11px;padding:2px 6px;border-radius:6px;background:#16352f;color:#63dec0}.tls-warn{background:#3a231c;color:#ff9e79}.card-footer a{color:#8de7d0;text-decoration:none;font-weight:650}.card-footer a:hover{text-decoration:underline}.empty{padding:36px;text-align:center;color:#a7b5c7;line-height:1.6}.empty strong{display:block;color:#e6edf6;font-size:16px}.foot{border-top:1px solid #253044;margin-top:45px;padding-top:20px;color:#7f91a8;font-size:12px;line-height:1.6}
@media(max-width:600px){.shell{padding:25px 18px 50px}.hero{align-items:start;flex-direction:column;margin:38px 0 26px}.stats{gap:8px}.stat{padding:14px 12px}.number{font-size:23px}.pill{font-size:10px}.section{align-items:start;flex-direction:column}}
"""


def render_dashboard(snapshot):
    esc = lambda value: html.escape(str(value), quote=True)
    services = snapshot["services"]
    up = sum(item["status"] == "up" for item in services)
    descriptions = {"up": "Health endpoint responded with an expected HTTP status.",
                    "http_error": "Health endpoint returned an unexpected HTTP status.",
                    "timeout": "Health endpoint did not respond before the socket timeout.",
                    "unreachable": "Health endpoint could not be reached."}
    labels = {"up": "Operational", "http_error": "HTTP error", "timeout": "Timeout", "unreachable": "Unreachable"}
    grouped = {}
    for item in services:
        cat = item.get("category", "general")
        grouped.setdefault(cat, []).append(item)
    sections = []
    for cat, items in grouped.items():
        cards = []
        cat_up = sum(item["status"] == "up" for item in items)
        for item in items:
            state = item["status"]
            detail = descriptions[state]
            if item["http_status"] is not None:
                detail += f' HTTP {item["http_status"]}.'
            tls_html = ""
            tls_days = item.get("tls_days_remaining")
            if tls_days is not None:
                tls_cls = "tls tls-warn" if tls_days <= 30 else "tls"
                tls_text = f"TLS expired ({tls_days}d)" if tls_days < 0 else f"TLS {tls_days}d"
                tls_html = f'<span class="{tls_cls}">{esc(tls_text)}</span>'
            link = (f'<a href="{esc(item["link_url"])}" target="_blank" rel="noopener noreferrer">Open service ↗</a>'
                    if "link_url" in item else '<span>No service link</span>')
            cards.append(f'''<article class="card"><div class="card-top"><div><h3>{esc(item["name"])}</h3><div class="meta-row"><span class="id">{esc(item["id"])}</span><span class="cat-badge">{esc(cat)}</span></div></div><span class="badge {esc(state)}">{esc(labels[state])}</span></div><p class="detail">{esc(detail)}</p><div class="card-footer"><span class="footer-meta"><span>{esc(item["elapsed_ms"])} ms</span>{tls_html}</span>{link}</div></article>''')
        sections.append(f'''<section class="cat-group"><div class="cat-header"><span class="cat-title">{esc(cat)}</span><span class="cat-count">{cat_up}/{len(items)} up</span></div><div class="grid">{"".join(cards)}</div></section>''')
    content = "".join(sections) if sections else '<div class="empty"><strong>No services configured</strong>Add explicit health endpoints to your configuration to start monitoring. Nothing is checked until you do.</div>'
    return f'''<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Superlab · Service overview</title><style>{CSS}</style></head><body><main class="shell"><header><div class="brand"><span class="mark">S</span> SUPERLAB</div><span class="pill">Operator console</span></header><section class="hero"><div><div class="eyebrow">Lab operations / overview</div><h1>Know what’s running.</h1><p class="sub">A live check of your explicitly configured services. Results reflect HTTP responses, not the overall health of your infrastructure.</p></div><a class="button" href="/">↻ &nbsp; Refresh checks</a></section><section class="stats" aria-label="Check summary"><div class="stat"><div class="label">Configured</div><div class="number">{len(services):02d}</div></div><div class="stat"><div class="label">Responding</div><div class="number good">{up:02d}</div></div><div class="stat"><div class="label">Needs attention</div><div class="number attention">{len(services)-up:02d}</div></div></section><div class="section"><h2>Services</h2><span>Check started {esc(snapshot["checked_at"])}</span></div>{content}<footer class="foot">Checks run on each refresh. A responding status indicates only that the configured endpoint returned an expected HTTP response. <a href="/api/status">View status API</a> · <a href="/metrics">Prometheus metrics</a></footer></main></body></html>'''


def normalize_authority(value):
    # Compare literal authorities, never DNS results or forwarded headers.
    if not value or value != value.strip():
        raise ConfigError("Invalid allowed host")
    validate_url("http://" + value + "/", "allowed host")
    parsed = urllib.parse.urlsplit("http://" + value + "/")
    if parsed.path != "/" or parsed.netloc != value:
        raise ConfigError("Invalid allowed host")
    return value.lower()


class BoundedHTTPServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    block_on_close = False
    allow_reuse_address = True

    def __init__(self, address, handler):
        self.connections = threading.BoundedSemaphore(MAX_CONNECTIONS)
        self.snapshots = threading.BoundedSemaphore(MAX_SNAPSHOTS)
        super().__init__(address, handler)

    def process_request(self, request, client_address):
        if not self.connections.acquire(blocking=False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except BaseException:
            self.connections.release()
            raise

    def process_request_thread(self, request, client_address):
        try:
            super().process_request_thread(request, client_address)
        finally:
            self.connections.release()

    def handle_error(self, request, client_address):
        # socketserver's default traceback includes the client's address.
        if not isinstance(sys.exc_info()[1], (ConnectionError, TimeoutError)):
            print("Superlab: request failed", file=sys.stderr)


class HeaderReader:
    """Record whether HTTP headers ended with a blank line, not an EOF."""
    def __init__(self, stream):
        self.stream = stream
        self.complete = False

    def readline(self, limit=-1):
        line = self.stream.readline(limit)
        if line in (b"\r\n", b"\n"):
            self.complete = True
        return line


class DashboardHandler(http.server.BaseHTTPRequestHandler):
    server_version = "Superlab"
    sys_version = ""

    def setup(self):
        super().setup()
        self.connection.settimeout(HEADER_TIMEOUT)
        self._header_lock = threading.Lock()
        self._headers_done = False
        self._headers_expired = False
        self._header_timer = threading.Timer(HEADER_TIMEOUT, self._expire_headers)
        self._header_timer.daemon = True
        self._header_timer.start()

    def _expire_headers(self):
        with self._header_lock:
            if not self._headers_done:
                self._headers_expired = True
                try:
                    self.connection.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass

    def _finish_headers(self):
        with self._header_lock:
            self._headers_done = True
            self._header_timer.cancel()
            return self._headers_expired

    def finish(self):
        self._finish_headers()
        super().finish()

    def log_message(self, format, *args):
        # Avoid logging potentially sensitive request paths or client details.
        pass

    def parse_request(self):
        stream = self.rfile
        reader = HeaderReader(stream)
        self.rfile = reader
        try:
            valid = super().parse_request()
        finally:
            self.rfile = stream
            expired = self._finish_headers()
        # http.client's parser accepts EOF as an implicit header terminator.
        # Do not run probes for a disconnected or timed-out partial request.
        if not valid or expired or not reader.complete:
            return False
        hosts = self.headers.get_all("Host", [])
        origins = self.headers.get_all("Origin", [])
        fetch_sites = self.headers.get_all("Sec-Fetch-Site", [])
        try:
            host = normalize_authority(hosts[0]) if len(hosts) == 1 else None
        except ConfigError:
            host = None
        if (host not in self.server.allowed_hosts or len(origins) > 1 or len(fetch_sites) > 1
                or (origins and origins[0].lower() != self.server.origin_scheme + "://" + host)
                or (fetch_sites and fetch_sites[0].lower() not in ("same-origin", "none"))):
            self.respond(403, "text/plain; charset=utf-8", b"Forbidden\n")
            return False
        return True

    def do_GET(self):
        if self.path == "/healthz":
            self.respond(200, "application/json; charset=utf-8", b'{"status":"ok"}')
        elif self.path in ("/", "/api/status", "/metrics"):
            # Reject any marker value, even an empty or duplicated one.
            if self.headers.get_all(PROBE_HEADER):
                self.respond(508, "text/plain; charset=utf-8", b"Probe loop rejected\n")
                return
            if not self.server.snapshots.acquire(blocking=False):
                self.respond(503, "text/plain; charset=utf-8", b"Checks busy\n")
                return
            try:
                snapshot = collect_status(self.server.config)
                if self.path == "/api/status":
                    body = json.dumps(snapshot, ensure_ascii=True).encode("utf-8")
                    content_type = "application/json; charset=utf-8"
                elif self.path == "/metrics":
                    body = render_metrics(snapshot).encode("utf-8")
                    content_type = "text/plain; version=0.0.4; charset=utf-8"
                else:
                    body = render_dashboard(snapshot).encode("utf-8")
                    content_type = "text/html; charset=utf-8"
            finally:
                self.server.snapshots.release()
            self.respond(200, content_type, body)
        else:
            self.respond(404, "text/plain; charset=utf-8", b"Not found\n")

    def respond(self, code, content_type, body):
        self.send_response(code)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
        self.end_headers()
        self.wfile.write(body)


def make_server(bind, port, config, extra_hosts="", origin_scheme="http"):
    if origin_scheme not in ("http", "https"):
        raise ConfigError("SUPERLAB_ORIGIN_SCHEME must be http or https")
    extra = set()
    if extra_hosts:
        extra = {normalize_authority(value.strip()) for value in extra_hosts.split(",")}
    server = BoundedHTTPServer((bind, port), DashboardHandler)
    actual_port = server.server_port
    hosts = {f"localhost:{actual_port}", f"127.0.0.1:{actual_port}", f"[::1]:{actual_port}"}
    if actual_port == 80:
        hosts.update({"localhost", "127.0.0.1", "[::1]"})
    server.allowed_hosts = hosts | extra
    server.origin_scheme = origin_scheme
    server.config = config
    return server


def healthcheck(port, bind="127.0.0.1"):
    """Check exactly the bound liveness endpoint, ignoring proxies and redirects."""
    host = "127.0.0.1" if bind in ("", "0.0.0.0", "::") else (f"[{bind}]" if ":" in bind and not bind.startswith("[") else bind)
    try:
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        with opener.open(f"http://{host}:{port}/healthz", timeout=3) as response:
            body = response.read(1025)
            return response.status == 200 and len(body) <= 1024 and json.loads(body) == {"status": "ok"}
    except (OSError, ValueError, UnicodeError, http.client.HTTPException, RecursionError):
        return False


def main():
    try:
        port = int(os.environ.get("SUPERLAB_PORT", "8080"))
        if not 1 <= port <= 65535:
            raise ValueError("port out of range")
        bind = os.environ.get("SUPERLAB_BIND", "127.0.0.1")
        if sys.argv[1:] == ["--healthcheck"]:
            return 0 if healthcheck(port, bind) else 1
        if sys.argv[1:]:
            raise ValueError("invalid arguments")
        config = load_config(os.environ.get("SUPERLAB_CONFIG", str(DEFAULT_CONFIG)))
        bind = os.environ.get("SUPERLAB_BIND", "127.0.0.1")
        server = make_server(bind, port, config, os.environ.get("SUPERLAB_ALLOWED_HOSTS", ""),
                             os.environ.get("SUPERLAB_ORIGIN_SCHEME", "http"))
    except (ConfigError, ValueError, OSError) as exc:
        # Do not print service URLs or underlying socket/config errors.
        message = str(exc) if isinstance(exc, ConfigError) else "Invalid arguments, bind address or port, or unable to bind"
        print(f"Superlab startup error: {message}", file=sys.stderr)
        return 1
    print(f"Superlab listening on {bind}:{port}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
