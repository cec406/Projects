# Superlab operator console

A small, private-first HTTP dashboard and JSON API for explicitly configured service checks. The included configuration is intentionally empty: no services are assumed to be available. Python 3.9+ is required; there are no third-party Python dependencies or frontend assets.

## Run on a host

```powershell
cd path\to\superlab
python app.py
```

Open <http://127.0.0.1:8080/>. To configure checks, copy `config.example.json` to `config.json`, edit it locally, and set `SUPERLAB_CONFIG` to its path before starting. For example, in PowerShell:

```powershell
Copy-Item config.example.json config.json
$env:SUPERLAB_CONFIG = './config.json'
python app.py
```

A configuration has this shape (the `.example` hostnames are reserved placeholders, **not** real lab addresses):

```json
{
  "timeout_seconds": 2,
  "services": [
    {
      "id": "example-service",
      "name": "Example service",
      "category": "platform",
      "health_url": "https://service.example/health",
      "link_url": "https://service.example/",
      "expected_status": [200, 401]
    }
  ]
}
```

Replace placeholders with destinations you explicitly trust and control. `link_url`, `category`, and `expected_status` are optional: `category` is a lowercase slug of at most 32 characters (default `"general"`), and `expected_status` is a list of 1 to 10 unique integer HTTP status codes (100–599; default is any 2xx). URLs must be absolute HTTP(S), without credentials, query strings, or fragments. Do not put tokens, passwords, or other secrets in the file or URL paths. The file is trusted configuration: anyone who can edit it can choose destinations the server contacts. Protect it accordingly. The app loads and validates configuration once on startup; restart after changes. A missing, malformed, or invalid config stops startup rather than silently checking the wrong targets. An empty `services` list is valid.

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `SUPERLAB_CONFIG` | bundled `config.example.json` | JSON configuration path |
| `SUPERLAB_BIND` | `127.0.0.1` | Listener address |
| `SUPERLAB_PORT` | `8080` | Listener port (1–65535) |
| `SUPERLAB_ALLOWED_HOSTS` | empty | Comma-separated additional exact Host authorities, e.g. `console.example:8443` |
| `SUPERLAB_ORIGIN_SCHEME` | `http` | Expected browser Origin scheme, `http` or `https`; use `https` when a trusted TLS-terminating proxy fronts the console |

## Docker

Build with `docker build -t superlab .` from this directory. A `python:3.13-alpine` base image is used; Docker may need to pull it and Alpine package updates during build. No Python application dependencies are downloaded, and unused `pip`/`ensurepip` packages are removed from the image. The image runs as a non-root user (`10001:10001`) and contains only the app and empty sample, not your local config.

For Docker's port forwarding, the process must listen on the container interface. Explicitly opt in to that and publish only on the host's loopback interface:

```powershell
docker run --rm -p 127.0.0.1:8080:8080 -e SUPERLAB_BIND=0.0.0.0 superlab
```

To use your configuration, additionally pass `-e SUPERLAB_CONFIG=/config/config.json -v "${PWD}/config.json:/config/config.json:ro"`. Ensure the mounted file is readable by container UID 10001. Docker syntax and file-sharing setup can vary by platform. If publishing a different host port, also opt in to the browser's actual Host authority, e.g. `-e SUPERLAB_ALLOWED_HOSTS=127.0.0.1:8081` for `-p 127.0.0.1:8081:8080`.

The container healthcheck runs `python app.py --healthcheck`: it requests only local `/healthz`, disables proxies and redirects, and requires HTTP 200 with the expected JSON. It does not check service health. Binding the process to an address other than container loopback or `0.0.0.0` may prevent this local healthcheck from connecting.

## Interfaces and behavior

- `GET /`: server-rendered dashboard grouped by `category`, with TLS expiry indicators when available; refresh to run checks again. No background polling or persisted history.
- `GET /api/status`: fresh checks as JSON with `checked_at` (UTC time the snapshot started, before checks are dispatched), and each configured service's `id`, `name`, `category`, `status`, `http_status`, `elapsed_ms`, optional `tls_days_remaining`, and optional `link_url`. Individual checks may start later. The check URL and exception details are not returned. `up` means an expected HTTP status (2xx by default, or any code in `expected_status`); other HTTP responses (including redirects unless listed) are `http_error`, and connection failures and timeouts are `unreachable` and `timeout`. For `https://` checks whose TLS handshake succeeds under Python's default verification, `tls_days_remaining` reports whole days until the peer certificate's `notAfter` (negative if expired; omitted for HTTP or when unavailable). These are endpoint observations, not guarantees about the service or node.
- `GET /metrics`: fresh checks in Prometheus text exposition format (`text/plain; version=0.0.4; charset=utf-8`), exposing `superlab_configured_services`, `superlab_service_up`, `superlab_service_latency_ms`, `superlab_service_http_status`, and `superlab_service_tls_days_remaining` gauges. Protected by the same Host/Origin/Fetch-Metadata, probe-loop (`508`), and snapshot concurrency (`503`) guards as `/` and `/api/status`.
- `GET /healthz`: process liveness only, returning `{"status":"ok"}`; it does not check configured services or readiness. Docker uses it for its health check.

Checks are GET requests to the configured URLs, without reading response bodies, following redirects, or using environment proxy settings. TLS certificate verification uses Python's defaults. At most 32 services can be configured, and at most 8 checks run concurrently per snapshot. `timeout_seconds` is a socket-operation timeout from 0.1 to 10 seconds (default 2), **not** a hard total deadline: DNS resolution and slow peers can take longer. No scheduler or automated recovery is included.

Up to 24 inbound connections are handled concurrently, with a three-second total deadline for request headers and a three-second socket inactivity timeout. Excess connections are closed. At most two dashboard/API snapshots run at once; further snapshot requests receive HTTP 503 rather than queueing. Liveness does not take a snapshot slot, so it can respond during slow checks **if an inbound slot is available**. Saturated connections, OS scheduling, DNS, and slow peers can still delay or prevent liveness; there is no availability guarantee or guaranteed total probe deadline. Disconnecting a dashboard client does not cancel already-running checks.

Each outgoing check carries `X-Superlab-Probe: 1`. Incoming marked requests to `/`, `/api/status`, and `/metrics` receive HTTP 508 without starting checks, preventing direct recursive probes; `/healthz` remains usable as a target. A reverse proxy or intermediary that strips the marker can defeat loop detection; the snapshot limit bounds concurrency but does not reliably identify all indirect loops. Do not configure the console's own dashboard/API, or an intermediary that routes back to them, as health endpoints. Preserve the marker when proxying. The marker is not an authentication mechanism.

### Host and browser-origin checks

The server accepts exactly one `Host` header. By default only `localhost`, `127.0.0.1`, and `[::1]` with the actual listener port are allowed (also without a port for port 80). Other authorities are rejected with 403, including DNS-rebinding hostnames. For a deliberately configured non-loopback address, port mapping, or trusted reverse proxy, explicitly add each exact external authority to `SUPERLAB_ALLOWED_HOSTS`, including the port if the client sends it. Entries are comma-separated; an example is `console.example:8443,console.example`. Do not use wildcards or allow untrusted hostnames. Host matching is literal, case-insensitive, and does not perform DNS lookups or trust forwarded headers. Setting `SUPERLAB_BIND` alone does not add a Host authority.

If a request contains `Origin`, it must exactly match the Host and `SUPERLAB_ORIGIN_SCHEME`; `null` and multiple origins are rejected. Set `SUPERLAB_ORIGIN_SCHEME=https` for a trusted HTTPS-terminating proxy and configure that proxy to pass the intended Host, preserve the probe marker, and restrict direct access to the backend. `Sec-Fetch-Site`, when supplied, must be `same-origin` or `none`; cross-site and same-site cross-origin browser requests are rejected. Clients without these headers, such as command-line tools, are allowed. Older browsers or clients that omit both headers cannot be distinguished from same-origin clients, so these checks are not complete CSRF protection or authentication. A local process can forge headers. Do not expose the console to untrusted users or networks.

The default listener is loopback only. There is **no authentication or TLS on the console itself**. The dashboard and API reveal configured service names, statuses, and optional service link URLs to anyone with access. Health endpoints may have side effects if they are not designed for GET checks. This tool does not determine cluster health, distinguish a cordoned node, or assume unreachable services are healthy.

## Tests

```powershell
python -m unittest discover -v
```

Tests use local loopback HTTP servers and need no external services.
