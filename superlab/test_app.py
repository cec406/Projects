import datetime
import io
import json
import os
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

import app


ROOT = Path(__file__).resolve().parent


class UpstreamHandler(BaseHTTPRequestHandler):
    calls = []
    lock = threading.Lock()

    def log_message(self, *args):
        pass

    def do_GET(self):
        with self.lock:
            self.calls.append(self.path)
        if self.path == "/slow":
            time.sleep(0.4)
        if self.path == "/redirect":
            self.send_response(302)
            self.send_header("Location", "/redirect-target")
        elif self.path == "/fail":
            self.send_response(503)
        elif self.path == "/unauth":
            self.send_response(401)
        else:
            self.send_response(204)
        self.end_headers()


class ServerContext:
    def __init__(self, server):
        self.server = server
        self.thread = threading.Thread(target=server.serve_forever, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self.server

    def __exit__(self, *args):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2)


def service(url, **overrides):
    return {"id": "example", "name": "Example", "health_url": url, **overrides}


class ConfigTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=ROOT)
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name) / "config.json"

    def load(self, obj):
        self.path.write_text(json.dumps(obj), encoding="utf-8")
        return app.load_config(self.path)

    def test_sample_is_empty_and_valid(self):
        config = app.load_config(ROOT / "config.example.json")
        self.assertEqual(config["services"], [])
        self.assertEqual(config["timeout_seconds"], 2)

    def test_valid_configuration_and_optional_link(self):
        config = self.load({"services": [service("https://service.example/health", link_url="http://service.example/")]})
        self.assertEqual(config["services"][0]["id"], "example")
        self.assertEqual(config["services"][0]["category"], "general")
        self.assertNotIn("expected_status", config["services"][0])
        self.assertEqual(config["timeout_seconds"], 2)

    def test_category_and_expected_status_validation(self):
        valid = service("https://service.example/health", category="k3s-platform", expected_status=[200, 401])
        config = self.load({"services": [valid]})
        self.assertEqual(config["services"][0]["category"], "k3s-platform")
        self.assertEqual(config["services"][0]["expected_status"], [200, 401])
        max_cat = service("https://service.example/health", category="a" * 32)
        self.assertEqual(self.load({"services": [max_cat]})["services"][0]["category"], "a" * 32)
        base = service("http://service.example/health")
        invalid_cases = [
            dict(base, category=""),
            dict(base, category="Platform"),
            dict(base, category="bad cat"),
            dict(base, category="-leading"),
            dict(base, category="a" * 33),
            dict(base, category=123),
            dict(base, expected_status=[]),
            dict(base, expected_status=200),
            dict(base, expected_status=[200, 200]),
            dict(base, expected_status=[True]),
            dict(base, expected_status=[False]),
            dict(base, expected_status=[200.0]),
            dict(base, expected_status=["200"]),
            dict(base, expected_status=[99]),
            dict(base, expected_status=[600]),
            dict(base, expected_status=list(range(200, 211))),
        ]
        for item in invalid_cases:
            with self.subTest(item=item), self.assertRaises(app.ConfigError):
                self.load({"services": [item]})

    def test_invalid_configurations(self):
        valid = service("http://service.example/health")
        cases = [
            {}, {"services": {}, "timeout_seconds": 2},
            {"services": [valid], "other": True},
            {"services": [valid, valid]},
            {"services": [dict(valid, id="Bad ID")]},
            {"services": [dict(valid, name=" ")]},
            {"services": [dict(valid, name="bad\nname")]},
            {"services": [dict(valid, unexpected="yes")]},
            {"services": [valid] * 33},
            {"services": [], "timeout_seconds": True},
            {"services": [], "timeout_seconds": 0},
            {"services": [], "timeout_seconds": 11},
            {"services": [], "timeout_seconds": 10 ** 1000},
        ]
        for value in cases:
            with self.subTest(value=value), self.assertRaises(app.ConfigError):
                self.load(value)

    def test_malformed_json_missing_file_and_duplicate_keys(self):
        with self.assertRaises(app.ConfigError):
            app.load_config(self.path)
        for raw in ('{', '{"services": [], "services": []}', '{"services": [], "timeout_seconds": NaN}',
                    '[' * 1100 + ']' * 1100):
            self.path.write_text(raw, encoding="utf-8")
            with self.subTest(raw=raw), self.assertRaises(app.ConfigError):
                app.load_config(self.path)

    def test_invalid_and_hostile_urls_are_rejected(self):
        invalid = ["javascript:alert(1)", "//service.example/health", "file:///etc/passwd",
                   "http://user:password@service.example/", "http://service.example/?token=x",
                   "http://service.example/#fragment", "http://service.example:99999/",
                   "http://service.example:/", "http://[::1]evil/", "http://service.example/\" onclick=\"alert(1)",
                   "http://service.example/<script>", "http://service.example\\@evil/", "http://é.example/"]
        for url in invalid:
            with self.subTest(url=url), self.assertRaises(app.ConfigError):
                self.load({"services": [service("http://service.example/health", link_url=url)]})
        with self.assertRaises(app.ConfigError):
            self.load({"services": [service("http://user:secret@service.example/")]})

    def test_valid_ipv6_and_ampersand_in_path(self):
        self.assertEqual(app.validate_url("http://[::1]:1234/path&more", "url"), "http://[::1]:1234/path&more")

    def test_invalid_extra_hosts_and_scheme_fail_before_binding(self):
        config = {"services": [], "timeout_seconds": 1}
        for host in ("evil.example/path", "user@evil.example", "evil.example,", "evil.example:bad"):
            with self.subTest(host=host), self.assertRaises(app.ConfigError):
                app.make_server("127.0.0.1", 0, config, host)
        with self.assertRaises(app.ConfigError):
            app.make_server("127.0.0.1", 0, config, origin_scheme="ftp")


class CheckTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.context = ServerContext(ThreadingHTTPServer(("127.0.0.1", 0), UpstreamHandler))
        server = cls.context.__enter__()
        cls.base = f"http://127.0.0.1:{server.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.context.__exit__(None, None, None)

    def check(self, path, timeout=1):
        return app.check_service(service(self.base + path), timeout)

    def test_success_and_non_2xx(self):
        success = self.check("/ok")
        self.assertEqual((success["status"], success["http_status"]), ("up", 204))
        failed = self.check("/fail")
        self.assertEqual((failed["status"], failed["http_status"]), ("http_error", 503))
        self.assertNotIn("health_url", success)

    def test_redirect_is_not_followed(self):
        with UpstreamHandler.lock:
            UpstreamHandler.calls.clear()
        result = self.check("/redirect")
        self.assertEqual((result["status"], result["http_status"]), ("http_error", 302))
        with UpstreamHandler.lock:
            self.assertEqual(UpstreamHandler.calls, ["/redirect"])

    def test_timeout_and_unreachable(self):
        self.assertEqual(self.check("/slow", timeout=0.1)["status"], "timeout")
        # Refusal behavior on unused ports varies by OS and firewall, so inject
        # the same exception urllib produces for a refused connection.
        with patch.object(app.urllib.request, "build_opener") as factory:
            factory.return_value.open.side_effect = urllib.error.URLError(ConnectionRefusedError("private detail"))
            result = app.check_service(service(self.base + "/"), 1)
        self.assertEqual(result["status"], "unreachable")
        self.assertIsNone(result["http_status"])
        self.assertNotIn("private detail", json.dumps(result))

    def test_checks_are_concurrent_and_ordered(self):
        barrier = threading.Barrier(4)
        services = [service(self.base, id=str(i)) for i in range(4)]

        def fake_check(item, timeout):
            barrier.wait(timeout=2)
            return {"id": item["id"]}

        with patch.object(app, "check_service", side_effect=fake_check):
            snapshot = app.collect_status({"services": services, "timeout_seconds": 1})
        self.assertEqual([item["id"] for item in snapshot["services"]], ["0", "1", "2", "3"])

    def test_snapshot_timestamp_is_captured_before_checks(self):
        instant = datetime.datetime(2026, 1, 2, 3, 4, 5, tzinfo=datetime.timezone.utc)
        with patch.object(app.datetime, "datetime", wraps=datetime.datetime) as clock:
            clock.now.return_value = instant

            def check(item, timeout):
                clock.now.assert_called_once()
                return {"id": item["id"]}

            with patch.object(app, "check_service", side_effect=check):
                snapshot = app.collect_status({"services": [service(self.base)], "timeout_seconds": 1})
        self.assertEqual(snapshot["checked_at"], "2026-01-02T03:04:05+00:00")

    def test_expected_status_matches_401_and_rejects_unlisted_2xx(self):
        unauth_ok = app.check_service(service(self.base + "/unauth", expected_status=[200, 401]), 1)
        self.assertEqual((unauth_ok["status"], unauth_ok["http_status"]), ("up", 401))
        self.assertEqual(unauth_ok["category"], "general")
        self.assertNotIn("tls_days_remaining", unauth_ok)

        unlisted_204 = app.check_service(service(self.base + "/ok", expected_status=[200, 401]), 1)
        self.assertEqual((unlisted_204["status"], unlisted_204["http_status"]), ("http_error", 204))

        default_401 = app.check_service(service(self.base + "/unauth"), 1)
        self.assertEqual((default_401["status"], default_401["http_status"]), ("http_error", 401))

    def test_parse_cert_days_remaining(self):
        now = datetime.datetime(2026, 6, 1, 12, 0, 0, tzinfo=datetime.timezone.utc)
        self.assertEqual(app.parse_cert_days_remaining("Jul 16 12:00:00 2026 GMT", now=now), 45)
        self.assertEqual(app.parse_cert_days_remaining("Jun 15 12:00:00 2026 GMT", now=now), 14)
        self.assertEqual(app.parse_cert_days_remaining("Jun  1 11:59:59 2026 GMT", now=now), -1)
        self.assertEqual(app.parse_cert_days_remaining("May 22 12:00:00 2026 GMT", now=now), -10)
        for bad in (None, "", "not-a-date", 12345):
            with self.subTest(bad=bad):
                self.assertIsNone(app.parse_cert_days_remaining(bad, now=now))


class EndpointTests(unittest.TestCase):
    def request(self, server, path):
        url = f"http://127.0.0.1:{server.server_port}{path}"
        return urllib.request.urlopen(url, timeout=3)

    def test_empty_dashboard_liveness_and_unknown_route(self):
        config = {"services": [], "timeout_seconds": 1}
        with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
            with self.request(server, "/") as response:
                page = response.read().decode()
                self.assertIn("No services configured", page)
                self.assertIn("default-src 'none'", response.headers["Content-Security-Policy"])
                self.assertEqual(response.headers["Cache-Control"], "no-store")
            with self.request(server, "/healthz") as response:
                self.assertEqual(json.load(response), {"status": "ok"})
            with self.request(server, "/api/status") as response:
                self.assertEqual(json.load(response)["services"], [])
            for path in ["/missing", "/api/status?url=http://example.com"]:
                with self.subTest(path=path), self.assertRaises(urllib.error.HTTPError) as caught:
                    self.request(server, path)
                self.assertEqual(caught.exception.code, 404)

    def test_status_api_runs_real_checks(self):
        with ServerContext(ThreadingHTTPServer(("127.0.0.1", 0), UpstreamHandler)) as upstream:
            base = f"http://127.0.0.1:{upstream.server_port}"
            config = {"services": [service(base + "/ok"), service(base + "/fail", id="failed")],
                      "timeout_seconds": 1}
            with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
                with self.request(server, "/api/status") as response:
                    snapshot = json.load(response)
                self.assertEqual([item["status"] for item in snapshot["services"]], ["up", "http_error"])
                self.assertEqual([item["http_status"] for item in snapshot["services"]], [204, 503])
                self.assertTrue(all("health_url" not in item for item in snapshot["services"]))
                with self.request(server, "/") as response:
                    page = response.read().decode()
                self.assertIn("Operational", page)
                self.assertIn("HTTP 503", page)
                self.assertNotIn(base, page)

    def test_hostile_names_and_links_are_escaped_and_health_url_is_private(self):
        name = '<img src=x onerror="alert(1)"> & Co'
        health_url = "http://private.example/secret-path"
        link = "https://service.example/path&more"
        item = service(health_url, name=name, link_url=link)
        snapshot = {"checked_at": "2026-01-01T00:00:00+00:00", "services": [{
            "id": item["id"], "name": name, "status": "unreachable", "http_status": None,
            "elapsed_ms": 1, "link_url": link}]}
        config = {"services": [item], "timeout_seconds": 1}
        with patch.object(app, "collect_status", return_value=snapshot):
            with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
                with self.request(server, "/") as response:
                    page = response.read().decode()
                self.assertNotIn(name, page)
                self.assertIn('&lt;img src=x onerror=&quot;alert(1)&quot;&gt; &amp; Co', page)
                self.assertIn('href="https://service.example/path&amp;more"', page)
                self.assertNotIn(health_url, page)
                with self.request(server, "/api/status") as response:
                    raw = response.read().decode()
                self.assertNotIn(health_url, raw)
                parsed = json.loads(raw)
                self.assertEqual(parsed["services"][0]["name"], name)
                self.assertEqual(parsed["services"][0]["link_url"], link)

    def test_liveness_does_not_check_services(self):
        config = {"services": [service("http://service.example/")], "timeout_seconds": 1}
        with patch.object(app, "collect_status", side_effect=AssertionError("should not check")):
            with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
                with self.request(server, "/healthz") as response:
                    self.assertEqual(response.status, 200)

    def test_metrics_exposition_label_escaping_and_dashboard_categories_tls(self):
        snapshot = {
            "checked_at": "2026-06-01T12:00:00+00:00",
            "services": [
                {
                    "id": "gitops",
                    "name": 'Argo "CD" \\ Main',
                    "category": "platform",
                    "status": "up",
                    "http_status": 401,
                    "elapsed_ms": 18,
                    "tls_days_remaining": 12,
                },
                {
                    "id": "vault",
                    "name": "Vault",
                    "category": "security",
                    "status": "unreachable",
                    "http_status": None,
                    "elapsed_ms": 42,
                },
                {
                    "id": "registry",
                    "name": "Registry",
                    "category": "platform",
                    "status": "up",
                    "http_status": 200,
                    "elapsed_ms": 9,
                    "tls_days_remaining": 90,
                },
            ],
        }
        self.assertEqual(app.escape_prom_label('a\\b"c\nd'), 'a\\\\b\\"c\\nd')
        config = {"services": [], "timeout_seconds": 1}
        with patch.object(app, "collect_status", return_value=snapshot):
            with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
                with self.request(server, "/metrics") as response:
                    self.assertEqual(response.headers["Content-Type"], "text/plain; version=0.0.4; charset=utf-8")
                    text = response.read().decode("utf-8")
                self.assertIn("# HELP superlab_configured_services ", text)
                self.assertIn("# TYPE superlab_configured_services gauge\nsuperlab_configured_services 3\n", text)
                escaped_labels = 'id="gitops",name="Argo \\"CD\\" \\\\ Main",category="platform"'
                self.assertIn(f"superlab_service_up{{{escaped_labels}}} 1\n", text)
                self.assertIn(f"superlab_service_latency_ms{{{escaped_labels}}} 18\n", text)
                self.assertIn(f"superlab_service_http_status{{{escaped_labels}}} 401\n", text)
                self.assertIn(f"superlab_service_tls_days_remaining{{{escaped_labels}}} 12\n", text)
                vault_labels = 'id="vault",name="Vault",category="security"'
                self.assertIn(f"superlab_service_up{{{vault_labels}}} 0\n", text)
                self.assertIn(f"superlab_service_latency_ms{{{vault_labels}}} 42\n", text)
                self.assertNotIn(f"superlab_service_http_status{{{vault_labels}}}", text)
                self.assertNotIn(f"superlab_service_tls_days_remaining{{{vault_labels}}}", text)

                with self.request(server, "/") as response:
                    page = response.read().decode("utf-8")
                self.assertIn('<span class="cat-title">platform</span>', page)
                self.assertIn('<span class="cat-title">security</span>', page)
                self.assertIn('<span class="tls tls-warn">TLS 12d</span>', page)
                self.assertIn('<span class="tls">TLS 90d</span>', page)
                self.assertIn('href="/metrics"', page)


class SecurityTests(unittest.TestCase):
    config = {"services": [], "timeout_seconds": 1}

    def raw_request(self, server, headers, path="/"):
        with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as sock:
            sock.settimeout(2)
            sock.sendall((f"GET {path} HTTP/1.1\r\n" + headers + "\r\n").encode("ascii"))
            response = b""
            while True:
                data = sock.recv(65536)
                if not data:
                    break
                response += data
            return response

    def test_hosts_origins_fetch_metadata_and_duplicate_headers(self):
        with ServerContext(app.make_server("127.0.0.1", 0, self.config, "console.example:8443", "https")) as server:
            port = server.server_port
            host = f"127.0.0.1:{port}"
            accepted = [f"Host: {host}\r\n", f"Host: localhost:{port}\r\n",
                        "Host: console.example:8443\r\nOrigin: https://console.example:8443\r\nSec-Fetch-Site: same-origin\r\n"]
            rejected = ["", "Host: evil.example\r\n", f"Host: {host}\r\nHost: evil.example\r\n",
                        f"Host: {host}\r\nOrigin: https://evil.example\r\n",
                        "Host: console.example:8443\r\nOrigin: http://console.example:8443\r\n",
                        f"Host: {host}\r\nOrigin: null\r\n", f"Host: {host}\r\nSec-Fetch-Site: cross-site\r\n",
                        f"Host: {host}\r\nSec-Fetch-Site: same-site\r\n",
                        f"Host: {host}\r\nOrigin: https://{host}\r\nOrigin: https://{host}\r\n"]
            for headers in accepted:
                with self.subTest(headers=headers):
                    self.assertIn(b" 200 ", self.raw_request(server, headers, "/healthz"))
            with patch.object(app, "collect_status", side_effect=AssertionError("rejected request ran checks")):
                for headers in rejected:
                    for path in ("/", "/metrics"):
                        with self.subTest(headers=headers, path=path):
                            self.assertIn(b" 403 ", self.raw_request(server, headers, path))

    def test_header_deadline_and_liveness_during_incomplete_header(self):
        with patch.object(app, "HEADER_TIMEOUT", 0.35):
            with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as slow:
                    slow.settimeout(1.5)
                    slow.sendall(b"GET / HTTP/1.1\r\nHost: ")
                    response = self.raw_request(server, f"Host: 127.0.0.1:{server.server_port}\r\n", "/healthz")
                    self.assertIn(b" 200 ", response)
                    # Keep sending before the per-operation socket timeout; the
                    # absolute header timer must still close this connection.
                    for _ in range(4):
                        time.sleep(0.1)
                        try:
                            slow.sendall(b"x")
                        except OSError:
                            break
                    try:
                        data = slow.recv(1024)
                        self.assertEqual(data, b"")
                    except socket.timeout:
                        raise AssertionError("incomplete headers were not closed by the deadline")
                    except OSError:
                        pass  # Windows and Unix report a shutdown differently.

    def test_incomplete_headers_with_valid_host_never_run_checks(self):
        with patch.object(app, "HEADER_TIMEOUT", 0.25), patch.object(app, "collect_status") as collect:
            with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                for timeout_case in (False, True):
                    with self.subTest(timeout_case=timeout_case):
                        with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as sock:
                            sock.settimeout(2)
                            sock.sendall(f"GET / HTTP/1.1\r\nHost: 127.0.0.1:{server.server_port}\r\n".encode())
                            if not timeout_case:
                                sock.shutdown(socket.SHUT_WR)
                            try:
                                self.assertEqual(sock.recv(1024), b"")
                            except ConnectionResetError:
                                pass
                collect.assert_not_called()

    def test_inbound_connection_limit_rejects_excess(self):
        started = threading.Barrier(3)
        original_setup = app.DashboardHandler.setup

        def signal_setup(handler):
            original_setup(handler)
            started.wait(timeout=2)

        with patch.object(app, "MAX_CONNECTIONS", 2), patch.object(app, "HEADER_TIMEOUT", 2):
            with patch.object(app.DashboardHandler, "setup", signal_setup):
                with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                    sockets = []
                    try:
                        for _ in range(2):
                            sock = socket.create_connection(("127.0.0.1", server.server_port), timeout=2)
                            sock.sendall(b"GET / HTTP/1.1\r\nHost: ")
                            sockets.append(sock)
                        started.wait(timeout=2)
                        with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as excess:
                            excess.settimeout(2)
                            try:
                                excess.sendall(b"GET /healthz HTTP/1.1\r\n\r\n")
                                self.assertEqual(excess.recv(100), b"")
                            except socket.timeout:
                                raise AssertionError("excess connection was not rejected")
                            except OSError:
                                pass
                    finally:
                        for sock in sockets:
                            sock.close()

    def test_liveness_and_busy_limit_while_checks_run(self):
        entered = threading.Barrier(app.MAX_SNAPSHOTS + 1)
        release = threading.Event()
        errors = []

        def slow_snapshot(config):
            entered.wait(timeout=3)
            if not release.wait(4):
                raise AssertionError("test did not release checks")
            return {"checked_at": "now", "services": []}

        def do_snapshot(port):
            try:
                with urllib.request.urlopen(f"http://127.0.0.1:{port}/api/status", timeout=5) as response:
                    response.read()
            except Exception as exc:
                errors.append(exc)

        with patch.object(app, "collect_status", side_effect=slow_snapshot):
            with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                threads = [threading.Thread(target=do_snapshot, args=(server.server_port,)) for _ in range(app.MAX_SNAPSHOTS)]
                try:
                    for thread in threads:
                        thread.start()
                    entered.wait(timeout=3)
                    host = f"Host: 127.0.0.1:{server.server_port}\r\n"
                    self.assertIn(b" 200 ", self.raw_request(server, host, "/healthz"))
                    self.assertIn(b" 503 ", self.raw_request(server, host, "/api/status"))
                    self.assertIn(b" 503 ", self.raw_request(server, host, "/metrics"))
                finally:
                    release.set()
                    for thread in threads:
                        thread.join(timeout=5)
                self.assertFalse(errors)

    def test_direct_recursive_probes_are_rejected_without_recursing(self):
        config = {"services": [], "timeout_seconds": 1}
        with ServerContext(app.make_server("127.0.0.1", 0, config)) as server:
            base = f"http://127.0.0.1:{server.server_port}"
            config["services"] = [service(base + "/"), service(base + "/api/status", id="api"),
                                  service(base + "/metrics", id="metrics"),
                                  service(base + "/healthz", id="health")]
            with urllib.request.urlopen(base + "/api/status", timeout=3) as response:
                snapshot = json.load(response)
            self.assertEqual([item["http_status"] for item in snapshot["services"]], [508, 508, 508, 200])
            self.assertEqual([item["status"] for item in snapshot["services"]],
                             ["http_error", "http_error", "http_error", "up"])
            for header in ("X-Superlab-Probe: \r\n", "X-Superlab-Probe: 1\r\nX-Superlab-Probe: 2\r\n"):
                for path in ("/", "/metrics"):
                    raw = self.raw_request(server, f"Host: 127.0.0.1:{server.server_port}\r\n" + header, path)
                    self.assertIn(b" 508 ", raw)

    def test_healthcheck_ignores_proxy_and_rejects_redirect_or_invalid_json(self):
        class FakeHealth(BaseHTTPRequestHandler):
            calls = []
            mode = "good"
            def log_message(self, *args):
                pass
            def do_GET(self):
                self.calls.append(self.path)
                if self.mode == "redirect" and self.path == "/healthz":
                    self.send_response(302)
                    self.send_header("Location", "/target")
                    self.end_headers()
                    return
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b'{"status":"ok"}' if self.mode != "bad" else b'{"status":"wrong"}')

        class FakeProxy(BaseHTTPRequestHandler):
            calls = []
            def log_message(self, *args):
                pass
            def do_GET(self):
                self.calls.append(self.path)
                self.send_response(500)
                self.end_headers()

        with ServerContext(ThreadingHTTPServer(("127.0.0.1", 0), FakeProxy)) as proxy:
            with ServerContext(ThreadingHTTPServer(("127.0.0.1", 0), FakeHealth)) as target:
                env = {"http_proxy": f"http://127.0.0.1:{proxy.server_port}",
                       "HTTP_PROXY": f"http://127.0.0.1:{proxy.server_port}", "no_proxy": "", "NO_PROXY": ""}
                with patch.dict(os.environ, env):
                    self.assertTrue(app.healthcheck(target.server_port))
                    child_env = dict(os.environ, SUPERLAB_PORT=str(target.server_port))
                    child = subprocess.run([sys.executable, str(ROOT / "app.py"), "--healthcheck"],
                                           env=child_env, capture_output=True, timeout=5)
                    self.assertEqual(child.returncode, 0, child.stderr)
                    FakeHealth.mode = "redirect"
                    self.assertFalse(app.healthcheck(target.server_port))
                    FakeHealth.mode = "bad"
                    self.assertFalse(app.healthcheck(target.server_port))
                self.assertEqual(FakeHealth.calls, ["/healthz", "/healthz", "/healthz", "/healthz"])
                self.assertEqual(FakeProxy.calls, [])

    def test_abrupt_disconnect_is_sanitized(self):
        stderr = io.StringIO()
        handled = threading.Event()
        original = app.BoundedHTTPServer.handle_error

        def record_error(server, request, address):
            original(server, request, address)
            handled.set()

        def fail_response(handler, *args):
            raise ConnectionResetError("sensitive client detail")

        with patch("sys.stderr", stderr), patch.object(app.BoundedHTTPServer, "handle_error", record_error):
            with patch.object(app.DashboardHandler, "respond", fail_response):
                with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                    with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as sock:
                        sock.sendall(f"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:{server.server_port}\r\n\r\n".encode())
                        sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                    self.assertTrue(handled.wait(2))
        self.assertEqual(stderr.getvalue(), "")

    def test_unexpected_handler_error_is_sanitized(self):
        stderr = io.StringIO()
        handled = threading.Event()
        original = app.BoundedHTTPServer.handle_error

        def record_error(server, request, address):
            original(server, request, address)
            handled.set()

        with patch("sys.stderr", stderr), patch.object(app.BoundedHTTPServer, "handle_error", record_error):
            with patch.object(app.DashboardHandler, "respond", side_effect=RuntimeError("private details")):
                with ServerContext(app.make_server("127.0.0.1", 0, self.config)) as server:
                    with socket.create_connection(("127.0.0.1", server.server_port), timeout=2) as sock:
                        sock.sendall(f"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:{server.server_port}\r\n\r\n".encode())
                        self.assertTrue(handled.wait(2))
        self.assertEqual(stderr.getvalue(), "Superlab: request failed\n")


if __name__ == "__main__":
    unittest.main()
