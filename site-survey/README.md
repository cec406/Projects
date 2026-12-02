# Site Survey

A small, offline-buildable Go CLI for an operator to check **explicitly authorized** site dependencies before deployment and hand off a concise, reviewable record. It answers: “Did these named dependencies respond from this machine, under these conditions?” It does not assess a release package, scan a network, or establish mission readiness.

**[View the synthetic handoff report](https://grizzlyse.com/site-survey/example.html) · [Portfolio work sample](https://grizzlyse.com/portfolio/#site-survey)**

## 90-second walkthrough (no external services)

Go 1.23 is required; there are no third-party dependencies. The module is `github.com/cec406/Projects/site-survey`. In one terminal, from this directory:

```sh
go run ./cmd/survey-fixture
```

In another:

```sh
go run ./cmd/site-survey -plan examples/local-plan.json -format text
go run ./cmd/site-survey -plan examples/local-plan.json -format json
go run ./cmd/site-survey -plan examples/local-plan.json -format html > survey-report.html
```

Open the HTML locally. The loopback fixture's `/ok` returns 200; `/fail` returns 503. The required service passes and optional dependency fails, so the overall outcome is **warning**. The program exits 1 (and `go run` prints `exit status 1`); this is expected. Stop the fixture with Ctrl-C. The supplied redacted `examples/fixture-report.json` and `examples/fixture-report.html` were generated with the same options against that fixture, redirecting stdout to files. They contain only synthetic labels and findings. To see a blocked result, make the second check required in a separate copy of the plan. To see a connection failure, stop the fixture and rerun.

Run `go run ./cmd/site-survey -help` or `-version` for CLI options. Delete the locally generated `survey-report.html` after the walkthrough, or save it in an appropriate evidence location. The fixture listens only on IPv4 loopback, defaults to port 18080, and supports `-port 0` for an ephemeral port (update a separate plan to match).

## Plan and operation

Start with the example and obtain permission for every endpoint. A JSON object has a `checks` array (1–256), evaluated in plan order for reporting. Each check has a unique `id` (letters, numbers, dot, underscore, dash), a one-line `name`, an explicit boolean `required`, a `type`, and a `timeout` duration from `10ms` to `30s`. Unknown fields, duplicate object keys (including case-insensitive aliases, at any nesting level), and invalid plans are rejected before any network activity. Maximum plan size is 1 MiB and JSON nesting is limited to 128 levels. Invalid-plan diagnostics omit plan field names, values and filenames; handle all stderr as potentially sensitive nonetheless. Types:

| Type | Fields | Passing condition |
| --- | --- | --- |
| `dns` | `host` | At least one address returned by the system resolver |
| `tcp` | `host`, `port` | TCP connection established |
| `http` | `url` | GET over HTTP or HTTPS returns 2xx |
| `cert` | `host`, `port`, optional `min_days` (0–3650) | TLS handshake and certificate/hostname verification succeed, and leaf certificate has at least the specified remaining days |

Hosts must be individual IPs or dotted DNS names; unspecified/multicast IPs, wildcards, CIDR, ranges, single-label names, and zone-scoped IPv6 are rejected. Ports are 1–65535. URLs must be `http` or `https` and cannot include userinfo, queries or fragments. HTTP paths may be specified. DNS results, HTTP bodies, response headers, certificate subjects, raw network errors and credentials are not recorded. No authentication or custom headers are supported. TLS verification is always enabled; there is no insecure mode. Redirects are not followed and count as a non-2xx failure. Ambient HTTP proxies are ignored. HTTPS uses the host's trust store and clock. Name resolution uses the system configuration, which may contact configured DNS servers and apply search suffixes or other resolver policies. Name resolution and TLS verification can involve local OS facilities. No telemetry, updates, dependencies or hidden external HTTP requests are made.

Control concurrency with `-concurrency` (1–32, default 4). Each check has its own deadline; Ctrl-C/SIGTERM cancels in-flight work and marks remaining checks failed. HTTP dials and TLS handshakes inherit the original check context even when Go's HTTP transport detaches its dial context; the worker waits for started dial work to unwind before taking another check. Cancellation cleanup can add time beyond the deadline. The limit applies to application-level checks and context-aware dial calls, not necessarily underlying OS resolver work: depending on the platform and resolver, an OS lookup may continue after Go returns from cancellation. Findings are printed in plan order, not completion order. Exit codes: **0** all pass; **1** optional failure(s), no required failure; **2** at least one required failure or cancellation affecting one; **3** invalid input, invocation, or output error. Always inspect the report as well as the code. Output to stdout can be redirected; diagnostics go to stderr. The program doesn't create evidence files itself.

By default endpoint targets are omitted from every format. `-include-targets` includes full host/port/URL (including paths) and should be used only when needed. Redaction is not anonymization: IDs and names are operator-supplied and **always appear**; don't put secrets, personal information, sensitive site names, or endpoint details in them. Plans themselves contain endpoints and may contain sensitive URL paths. Review and protect both plan and evidence according to your organization's handling policy; HTML and JSON can be shared only after review. The self-contained HTML escapes content, has no scripts or remote resources, and reports observations rather than a fabricated timestamp, location, or sign-off.

## Interpretation and boundaries

Application probes connect only to explicit hosts/URLs in the plan and their DNS-resolved addresses, in addition to resolver traffic described above; each HTTP GET may have side effects on a poorly designed endpoint. Choose safe endpoints and obtain authorization. DNS infrastructure, routing, load balancing, system resolver configuration and trust stores influence results. DNS answers can change between checks. A TCP connection does not prove application health; 2xx does not prove correctness; a verified certificate does not prove the system is secure. There are no retries, historical comparisons, certificate revocation checking, authentication, ICMP, scanning, remediation, or compliance certification. A pass is a point-in-time observation from the running machine, not an availability guarantee. Investigate failures with the responsible service/network team and rerun after changes.

## Design and verification

`internal/survey` owns strict plan validation, the bounded scheduler, ordered results, and a `Prober` interface; `network.go` adapts DNS, TCP, HTTP and TLS. `internal/report` renders the same result model to text, JSON or escaped standalone HTML. The CLI handles arguments, signals and exit codes. The synthetic server is separate from production probing. Tests use loopback ephemeral servers, an injected dialer and a fake DNS resolver, never external networks. They exercise duplicate-key rejection before probing, redirect refusal, proxy bypass, timeouts, cancellation, and dial-worker draining; race tests complement but do not prove the absence of all runtime or OS-level lingering work.

```sh
gofmt -w cmd internal
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

Race tests require a working C compiler. No `go get`, network access, or dependency download is needed.
