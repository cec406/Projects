# Caleb E. Clark | Forward-deployed engineering

I build and integrate software around how operators work, then deploy it on the infrastructure they have. My work spans TAK and workplace systems integration, disconnected edge delivery, operator-facing applications, and training. Public Go, C++, and gRPC labs explore CoT integration and UAS telemetry using synthetic data.

**[Live engineering portfolio](https://grizzlyse.com/portfolio/) · [15-minute FDE review](FDE-WALKTHROUGH.md) · [Project catalog](https://grizzlyse.com/projects/) · [Engineering Lab](https://grizzlyse.com/lab.html) · [LinkedIn](https://www.linkedin.com/in/caleb-clark-4a638b28b/)**

## Start here

**Reviewing for a forward-deployed role?** Start with the workplace TAK and VPN capability map and the disconnected K3s validation. Then inspect the synthetic Go CoT/gRPC integration lab and C++ MAVLink telemetry replay. The remaining samples show operator software, data migration, and release handoff.

| What to evaluate | Work sample | What to inspect |
| --- | --- | --- |
| Workplace infrastructure and security | **Ubuntu services and remote access** · Built an Ubuntu Server environment for TAK and self-hosted tools, managed containerized services with Dockge, and used Wazuh and CrowdSec. The environment also included Nessus, Trivy, and Prometheus/Grafana dashboards. Tailscale with MagicDNS and an MFA-protected Cloudflare Tunnel offered separate remote-access paths. | [Capability map](infrastructure-project/architecture.md) · [Sample operations checks](infrastructure-project/operations.md) · [Independent VPN field notes](https://grizzlyse.com/lab.html#vpn) |
| Kubernetes under connectivity constraints | **Disconnected K3s delivery** · I deployed the sample web workload in a disconnected lab. Its Zarf package bundles the image and manifests. The separate Flux/Kustomize example shows persistent services and network policy; it still needs mirrors to run fully offline. | [Validation notes](k3s-airgap-gitops-platform/validation.md) · [Runbook](k3s-airgap-gitops-platform/) · [Zarf package](k3s-airgap-gitops-platform/zarf-packages/airgap-web/zarf.yaml) · [Flux manifests](k3s-airgap-gitops-platform/clusters/edge-node/) |
| Site assessment and handoff (Go) | **Site Survey** · Check explicitly authorized DNS, TCP, HTTP, and TLS certificate dependencies against a plan. Required failures and optional warnings produce redacted operator handoff reports; the published example uses synthetic loopback services. | [Go source and tests](site-survey/) · [Sample handoff report](https://grizzlyse.com/site-survey/example.html) · [Limitations](site-survey/README.md#interpretation-and-boundaries) |
| Edge integration (Go + gRPC + REST) | **CoT Edge Gateway** · Synthetic Cursor-on-Target integration lab with TCP/UDP ingestion, strict XML validation, durable bounded store-and-forward across outages, REST and gRPC APIs, diagnostics, and measured benchmarks. | [Source and proto](cot-edge-gateway/) · [Benchmark report](cot-edge-gateway/reports/benchmark.json) · [Portfolio notes](https://grizzlyse.com/portfolio/#cot-edge-gateway) |
| UAS telemetry diagnostics (C++20) | **MAVLink Telemetry Replay** · Dependency-free MAVLink v2 stream parser and replay CLI with X.25 CRC checks, fragmented-read handling, sequence-gap detection, malformed-input tests, and measured benchmarks on synthetic captures. | [Source and fixtures](mavlink-replay/) · [Benchmark report](mavlink-replay/reports/benchmark.json) · [Portfolio notes](https://grizzlyse.com/portfolio/#mavlink-replay) |
| Operator-facing software | **GrizzWorks** · Browser demo + self-hosted app. A work order flows through jobs, stock, quotes, and invoicing. The shared JavaScript engine posts balanced entries and corrects posted invoices with reversals. | [Try the seeded work-order board](https://grizzlyse.com/dashboard/?demo=1#/workorders) · [Wall display](https://grizzlyse.com/dashboard/display.html) · [Engine](grizzworks-engine/shared/erp.js) · [Tests](grizzworks-engine/tests/erp.test.js) · [Full Node app](https://github.com/cec406/applications/tree/main/dashboard) |
| JavaScript and Node.js delivery | **Release Board** · Evidence-backed deployment checks, an audit trail, optimistic concurrency, and live updates. The browser demo uses local fictional data; the self-hosted Node server persists shared state without external dependencies. | [Try the board](https://grizzlyse.com/release-board/?demo=1) · [Server and client](release-board/) · [Tests](release-board/tests/) |
| Go and C++ offline tools | **Field Journal and Stock Reconcile** · A local-first Go operations journal with a CLI, REST API, and embedded dashboard, plus a C++20 inventory reconciliation CLI with strict CSV validation and deterministic reports. | [Go journal](field-journal/) · [C++ reconciler](stock-reconcile/) · [Portfolio notes](https://grizzlyse.com/portfolio/#systems-tools) |
| Local AI and handoff | **Portable GPU inference** · Built an Arch WSL environment with Ollama, local models up to 24B parameters, task-specific agents, and an Open WebUI browser interface. Also used Tailscale to reach on-site inference. Public artifacts are synthetic examples, not the original distribution. | [WSL portability runbook](local-ai-deployment/wsl-portability.md) · [Container reference and offline checks](local-ai-deployment/) |
| Operator and developer enablement | **Grizzly Range and GitCI/CD Hero** · Five independent browser training apps, a shared progress view, and 12 graded work orders. GitCI/CD Hero includes 8 tracks and 46 chapters using simulated Git and CI engines. | [Range desktop](https://grizzlyse.com/range/) · [Range design notes](https://grizzlyse.com/portfolio/#range) · [Git engine](gitcicd-hero/js/git.js) · [CI engine](gitcicd-hero/js/ci.js) · [Self-test](gitcicd-hero/tools/selftest.js) |

The workplace documentation leaves out private configurations, credentials, and data. The [illustrative Compose file](infrastructure-project/compose.yaml) is a separate local example, not a workplace export. The GrizzWorks extract in this repository contains the shared engine, not the full application. Use sample data in public demos.

## Implementation and release handoff

**[GrizzWorks migration rehearsal](grizzworks-migration/)** — Review a messy CSV before writing a candidate backup, then verify the restore against a disposable GrizzWorks Node server. The recorded fixture run imported four work orders totaling 7.50 estimated hours, preserved the original row, and proposed zero new records on replay. See the [blocked preview](grizzworks-migration/reports/blocked.json) and [lab result](grizzworks-migration/reports/lab-result.json).

**[Edge Deployment Readiness Kit](edge-readiness/)** — A runnable Python CLI checks target architecture and package checksums before an operator deploys. Compare the [wrong-revision block](edge-readiness/reports/blocked.json) with the [passing staging report](edge-readiness/reports/staged.json). Both reports use synthetic files; the [post-deploy HTTP test](edge-readiness/test_readiness.py) runs against a local test server, not K3s.

## Go, C++, gRPC, and JavaScript applications

**[Site Survey](site-survey/)** — A Go CLI for checking explicitly authorized DNS, TCP, HTTP, and TLS certificate dependencies before a deployment. It runs bounded checks and generates redacted text, JSON, or a self-contained HTML handoff. Inspect the [synthetic example report](https://grizzlyse.com/site-survey/example.html); a pass is a point-in-time observation, not a security audit or readiness guarantee.

**[CoT Edge Gateway](cot-edge-gateway/)** — A synthetic Go integration lab for Cursor-on-Target (ATAK/CoT) workflows: TCP/UDP XML ingestion, validation, deduplication, a bounded durable store-and-forward queue across outages, REST and gRPC APIs, an embedded diagnostic dashboard, and measured [benchmark results](cot-edge-gateway/reports/benchmark.json).

**[MAVLink Telemetry Replay](mavlink-replay/)** — A dependency-free C++20 UAS telemetry diagnostic library and CLI: MAVLink v2 stream decoding across fragmented reads, X.25 CRC validation, sequence-gap detection, malformed-input handling, synthetic binary fixtures, and measured [benchmark results](mavlink-replay/reports/benchmark.json).

**[Release Board](release-board/)** — A dependency-free Node.js service and vanilla browser client for deployment handoff. Required checks need evidence before a release can become ready; revision checks reject stale writes, and Server-Sent Events update connected screens. [Try the browser demo](https://grizzlyse.com/release-board/?demo=1) or inspect the [API and architecture notes](release-board/README.md).

**[Field Journal](field-journal/)** — A standard-library-only Go application for offline operations notes, issues, maintenance, and shift handoff. It combines a CLI, embedded web dashboard, REST API, durable JSON Lines replay, and repeat-safe event IDs. The [test suite](field-journal/) exercises storage, validation, HTTP behavior, and concurrent access.

**[Stock Reconcile](stock-reconcile/)** — A C++20 CLI that validates opening stock and signed movement CSVs, detects conflicting duplicate events and negative balances, and emits stable text or JSON audit reports. Review the [fixtures](stock-reconcile/fixtures/), [sample reports](stock-reconcile/expected/), and dependency-free tests.

## Supporting work

- **[Field Relay](field-relay/)** — a synthetic store-and-forward telemetry prototype: three local durable queues hold observations when delivery stops, then flush with idempotent event-ID deduplication. Verified with 55 Python tests, 8 browser fixtures, and a local outage/replay rehearsal; no physical hardware, SATCOM, or real links are connected. See the [architecture](field-relay/docs/architecture.md) and [security notes](field-relay/docs/security.md).
- **[Superlab](superlab/)** — a private K3s lab with a service health console. Restored scheduling after a blocked maintenance drain, verified four HTTP checks, and installed the console from a local Zarf archive. See the [incident notes](superlab/docs/incident-kured-drain.md) and [deployment evidence](superlab/docs/supply-chain.md).
- **[Versioned container delivery](container-delivery/)** — a reference [pipeline](container-delivery/release.yml) builds and tags an image, runs a Trivy scan, and checks the HTTP response. It is not an active deployment workflow.
- **[Python and SQLite shop reference](shop-operations/)** — balanced ledger entries and repeat-safe event processing. A separate Python example, not the GrizzWorks backend.
- **[AFT Forge](https://grizzlyse.com/aft-forge/)** — React/TypeScript fitness planner with local data, backup export, and a [Pages build and verification workflow](https://github.com/cec406/grizzlyse/blob/main/.github/workflows/deploy.yml).
- **[Deployment playbook](https://grizzlyse.com/solutions.html)** — operator discovery, go-live criteria, fallback, and handoff. The worked example is a rollout plan, not a client outcome.
- **[Python apps and games](https://grizzlyse.com/projects/#python)** — Tkinter and terminal utilities, Python/SQLite, and defensive security tools. See the [games section](https://grizzlyse.com/projects/#games) for Pygame and text adventures.
- **[Learning apps and simulations](https://grizzlyse.com/projects/#education)** — math, computing and security awareness. The catalog also covers [language practice](https://grizzlyse.com/projects/#languages) and live browser games.

## Repository map

| Repository | Start here |
| --- | --- |
| **Projects** (this repo) | Evidence index: runnable Go, C++, Node.js, JavaScript, and Python samples, plus project READMEs, reference manifests, tests, and runbooks. |
| **[grizzlyse](https://github.com/cec406/grizzlyse)** | Source for the public site, portfolio, Pages workflow, and browser apps. |
| **[applications](https://github.com/cec406/applications)** | Deployable GrizzWorks and Shop Ops source, tests, and packaging. |
| **[Python-applications](https://github.com/cec406/Python-applications)** | Tkinter utilities, Pygame, and console projects. |

For the account landing page, use the canonical [GitHub profile README draft](GITHUB-PROFILE.md). It only becomes the profile README after it is copied to the root of `cec406/cec406`; editing this repository does not change the account profile.

**Recruiting:** [Email Caleb](mailto:info@grizzlyse.com?subject=Recruiting%20inquiry%20for%20Caleb%20Clark) · [LinkedIn](https://www.linkedin.com/in/caleb-clark-4a638b28b/) · [GitHub profile](https://github.com/cec406)
