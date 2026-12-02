# Superlab — private-first platform engineering and Zarf delivery

An ongoing forward-deployed engineering (FDE) and DevSecOps project built on a real single-server Kubernetes lab. Rather than presenting a clean-room demo with mock green lights, Superlab inventories an existing constrained environment, diagnoses a live cluster outage without destroying state, ships a hardened zero-dependency operator console with Prometheus telemetry, and packages it with Zarf and verifies installation from a local archive.

**Verified on 2026-12-01:** The standalone Docker console runs privately on the lab host. After controlled recovery of the single-node K3s cluster and changing the Uptime Kuma probe to `/dashboard`, all four configured HTTP checks returned `200`. These were endpoint checks, not end-to-end workflows. The pending OS reboot is still outstanding. A separate, empty-config console was installed into K3s from a local Zarf archive.

## Engineering highlights

- **Real-world incident analysis over blind fixes:** Initial read-only inventory uncovered an active Kured maintenance drain deadlocked against a zero-disruption `PodDisruptionBudget` on the Zarf internal registry (leaving 20 pods pending and six `Delete`-reclaim PVCs at risk). Documented the root cause, why naive `kubectl uncordon` or PDB deletion fails, and a staged recovery runbook in [docs/incident-kured-drain.md](docs/incident-kured-drain.md).
- **Zero-dependency, hardened operator console (`app.py`):**
  - Python standard library only; runs independently of K3s so operators retain visibility during cluster outages.
  - Explicit server-side allowlist configuration (no user-supplied probe URLs), no ambient proxy usage, no redirect following, bounded connection/snapshot concurrency, inbound header deadlines, strict `Host`/`Origin`/`Sec-Fetch-Site` enforcement, recursive probe-loop rejection (`508`), HTML escaping, and restrictive CSP.
  - Supports service `category` grouping, per-service `expected_status` codes (e.g. `[200, 401]` for auth-gated endpoints), HTTPS TLS certificate expiry tracking (`tls_days_remaining`), JSON status API (`/api/status`), and standard Prometheus exposition (`/metrics`).
  - **29/29** unit and security regression tests passing (`test_app.py`).
- **Measured supply-chain hardening (59 HIGH → 0 HIGH/CRITICAL):**
  - Scanned candidate base images with Trivy instead of assuming minimal images are cleaner. Reduced the reported high-severity findings from 59 (including 5 in Python packaging dependencies) to zero by moving to `python:3.13-alpine`, applying `apk upgrade --no-cache`, and stripping unused `pip`/`ensurepip`.
  - Generated a CycloneDX SBOM and verified **0 HIGH / 0 CRITICAL** findings on 2026-12-01. See [docs/supply-chain.md](docs/supply-chain.md).
- **Local-archive Kubernetes delivery (`deploy/`):**
  - The release ran in a Pod Security Admission `restricted` namespace as UID `10001`, with read-only root filesystem, all capabilities dropped, `RuntimeDefault` seccomp, a `ClusterIP` service, no ingress, and deny egress. Port-forward verified liveness, empty status/metrics, and wrong-Host rejection. The optional `ServiceMonitor` registered one active Prometheus target reporting `up`; the in-cluster configuration contains no probes.
  - Zarf release `0.3.0` (`zarf.dev/v1beta1`) was built from a version-tagged image in the local Docker daemon, checksum-verified, and deployed from an approximately 20 MB unsigned archive. This was a connected-cluster install, not an isolated air-gap qualification.

## Access the console (private-first)

From an authorized Tailnet client, open `http://<TAILSCALE_ADDRESS>:18080/` (dashboard), `/api/status` (JSON), or `/metrics` (Prometheus). Substitute the host's Tailscale address; the host instance binds to that address and allowlists its exact `Host` authority, including port `18080`. HTTP travels inside the encrypted Tailnet; the console does not provide TLS or a login of its own. The in-cluster instance is separate and does not run the four host probes.

[Usage and configuration](USAGE.md) · [Tests](test_app.py) · [K8s manifests](deploy/k8s/) · [Zarf package](deploy/zarf/zarf.yaml)

## Engineering notebook

- [Architecture and trust boundaries](docs/architecture.md)
- [Incident analysis: Kured / Zarf PDB deadlock](docs/incident-kured-drain.md)
- [Supply chain, Trivy results, and Zarf bundle](docs/supply-chain.md)
- [Security model](docs/security.md)
- [Starting baseline](docs/baseline.md)
- [Operations log and runbook](docs/operations.md)
- [Design decisions](docs/decisions.md)
- [Roadmap](docs/roadmap.md)

## Scope and honest limitations

This is a single-node lab, not a highly available production cluster. Keep the unauthenticated console off public and untrusted networks. Trivy results are point-in-time observations, the Zarf package is unsigned, and an isolated air-gap install and full backup restores have not been tested. As of 2026-12-02, the [GitHub Actions workflow](../.github/workflows/superlab.yml) has no successful GitHub run recorded; see the [run history](docs/supply-chain.md#boundaries-and-remaining-work). Real endpoint configuration stays on the server.
