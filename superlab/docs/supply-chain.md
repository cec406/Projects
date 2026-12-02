# Supply chain, image hardening, and Zarf delivery

Recorded on **2026-12-01** on the lab host. Vulnerability scan results are point-in-time observations against the vulnerability database current at scan time, not permanent guarantees.

## Image hardening: measured before and after

Because the Superlab operator console uses only the Python standard library, any third-party package manager or extra OS tooling in the container base image is unnecessary attack surface.

| Candidate base image | OS packages | HIGH CVEs | CRITICAL CVEs | Zarf bundle size | Notes |
| --- | --- | --- | --- | --- | --- |
| `python:3.13-slim` (Debian 13.8) | 87 | 59 (54 OS + 5 Python) | 0 | 42 MB | All 5 Python HIGH CVEs came from unused `pip`/`setuptools`/`urllib3`/`msgpack` bundled in the base image. |
| `gcr.io/distroless/python3-debian12:nonroot` | — | Multiple | Present | — | Tested and rejected: Debian 12 / Python 3.11 carried CRITICAL CVEs (`libsqlite3-0`, `zlib1g`). |
| `python:3.13-alpine` (unmodified) | 29 | 7 (2 OS + 5 Python) | 0 | — | 2 HIGH CVEs in `libcrypto3`/`libssl3` (fixed in `3.5.9-r2`) plus the same 5 unused `pip` CVEs. |
| **`python:3.13-alpine` + `apk upgrade` + strip `pip`/`ensurepip`** | **29** | **0** | **0** | **20 MB** | Selected for `superlab/Dockerfile`; runs as non-root UID `10001`. |

### Verified artifacts on the lab host

- **Release-image rescan:** The exact `superlab-console:0.3.0` image was exported to an image tar and rescanned from that file on 2026-12-01 using a digest-pinned Trivy container, without a Docker socket mount. The `HIGH,CRITICAL` scan returned **0 findings**; Trivy generated a CycloneDX **1.7** SBOM. All **29 tests** passed.
- **Zarf release:** Package config API `zarf.dev/v1beta1`, release `0.3.0`, amd64. The versioned image tag was resolved using `source: daemon` from the local Docker daemon. The resulting `.tar.zst` archives are approximately 20 MB. The deployed archive's verified SHA-256 was `55026a555b11a6f128301fcf9ba286958f6a2434ed8513789d7aae345cf3943a`. Zarf reported `signed: false`; the checksum identifies the bytes, not the publisher.
- **Kubernetes install:** The local archive was installed into the separately created `restricted` namespace, which already existed at deploy time. Rollout was ready, and the observed Pod image spec referenced the in-cluster Zarf registry. The Pod ran as UID `10001`; exposure was ClusterIP only, with no ingress. The console shipped with no probe targets and a deny-egress policy. Two scoped smoke tests returned TCP connection refusals: console pod to the Gitea Service (which responded from its own namespace), and Gitea pod to the console Service. These tests are not an exhaustive network policy audit. The optional `ServiceMonitor` registered one active Prometheus target, health `up` with an empty `lastError`, in job `serviceMonitor/superlab/superlab-console/0`. A Prometheus query returned `superlab_configured_services=0` for the Kubernetes instance. This verifies ingestion, not any in-cluster service probes.

## Reproduce the local-archive check

From the `superlab` directory on an amd64 build host with Docker and Zarf:

```sh
python3 -m unittest discover -v
docker build -t docker.io/library/superlab-console:0.3.0 .
docker save -o superlab-console-0.3.0-image.tar docker.io/library/superlab-console:0.3.0
kubectl kustomize deploy/k8s >/dev/null
zarf package create deploy/zarf --confirm
```

For a rescan, mount the image tar read-only into an approved digest-pinned Trivy container. Run `trivy image --input /scan/image.tar --scanners vuln --severity HIGH,CRITICAL --exit-code 1` and `trivy image --input /scan/image.tar --format cyclonedx` for the SBOM; no Docker socket is needed. Allow for vulnerability database retrieval or stage the database first. For the original release archive, verify against the recorded SHA-256 before installation; a rebuild is not expected to reproduce the original hash (the build uses a moving base tag and OS package updates).

In a Zarf-initialized cluster, prepare the `superlab` namespace with Pod Security Admission `restricted` before installing (`kubectl apply -f deploy/k8s/namespace.yaml` in the reviewed context). Set `ARCHIVE` to the reviewed local archive path:

```sh
sha256sum "$ARCHIVE"
zarf package deploy "$ARCHIVE" --confirm
kubectl -n superlab rollout status deployment/superlab-console
kubectl -n superlab get pods,svc,ingress
kubectl -n superlab port-forward svc/superlab-console 8080:8080
```

From another terminal, check `http://127.0.0.1:8080/healthz`, `/api/status` (empty services), and `/metrics` (`superlab_configured_services 0`). `curl -i -H 'Host: wrong.example:8080' http://127.0.0.1:8080/healthz` should return `403`.

## Boundaries and remaining work

- The local archive was installed in a connected cluster. A fully isolated install with staged prerequisites and external connectivity disabled has not been qualified.
- The release is unsigned; a controlled signing and verification process is still needed.
- The source and sanitized runbooks are public; the live lab remains private. The [December 1](https://github.com/cec406/Projects/actions/runs/46720060714) and [December 2](https://github.com/cec406/Projects/actions/runs/46786454614) GitHub Actions runs failed during job setup before executing checks. The December 2 error was `Unable to resolve action aquasecurity/setup-trivy@v0.2.1, unable to find version v0.2.1`: the old SHA-pinned Trivy action referenced that removed nested tag. The local workflow now pins Trivy action v0.36.0 by full commit SHA; it pins setup-trivy v0.2.6 by SHA internally. Trivy v0.70.0 is selected explicitly and action caching is disabled. This addresses the observed missing reference but has **not** been rerun on GitHub; the local test and scan results above are separate evidence.
- The Trivy action and setup pins were checked against the [upstream action release](https://github.com/aquasecurity/trivy-action/releases/tag/v0.36.0), its [nested setup action](https://github.com/aquasecurity/setup-trivy/blob/3fb12ec12f41e471780db15c232d5dd185dcb514/action.yaml), and the [March 2026 supply-chain advisory](https://github.com/aquasecurity/trivy/security/advisories/GHSA-69fq-xp46-6x23). The inactive [container-delivery template](../../container-delivery/release.yml) used the removed `0.33.1` tag; its restored source pins setup-trivy v0.2.4 by SHA, but the action version is affected by a separate [input-injection advisory](https://github.com/aquasecurity/trivy-action/security/advisories/GHSA-9p44-j4g5-cfx5). The template now uses the same action and binary versions. The installer checks downloaded archives against upstream checksums; these workflow steps do not independently verify artifact signatures. Vulnerability databases and base images remain external, changing inputs.
- The scan is point-in-time evidence, not a security guarantee. Maintain a regular rebuild and rescan cadence.
