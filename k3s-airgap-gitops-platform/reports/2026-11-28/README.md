# Disconnected workload validation — 2026-11-28 UTC

**Result:** The sample workload rolled out on a disposable local K3s node while the guest was isolated from external networks. The readiness kit validated the two real Zarf archives, then checked HTTP 200 through a Kubernetes port-forward. This is a run of the sample workload, **not** validation of the Flux platform.

## Environment and provenance

- Git commit: `b0f1807bc983a4f0e6a1ed0f5f328ecc5bdf834e`; package YAML SHA-256 `7c2121495c0d1f65200943e67134e41f0fb5eafe7a45af87260aa96e53adfdb0`; workload manifest SHA-256 `1ded4cbce7a290ce346d5d1418d4dfc4a70615724c95b725f0ce2862fe5eb9fd`.
- QEMU/KVM guest, Ubuntu 24.04.5 LTS, amd64; K3s `v1.37.2+k3s1`, Zarf `v1.0.1`, Python `3.12.3`. K3s binary and air-gap images and Zarf init were checked against their upstream release SHA-256 files. This checked downloaded checksums; it did not verify the Zarf package signature. Zarf warned that its init signature was not verified.
- The connected builder created the workload archive from the repo YAML with `zarf package create --confirm`, including an SBOM. The [release manifest](release.json) and two archives were transferred to the guest; archives are not committed. The nginx tag is not pinned to a digest in the source YAML.
- QEMU user networking used `restrict=on,ipv6=off`; the only forwarded port was SSH on host loopback for transferring files and running checks. The guest had no IPv4 default route. From the guest, a DNS-based request to Docker Hub failed with curl error 6; a separate request using `--resolve` and a public registry IP failed with curl error 7. These checks and the VM restriction document this lab's isolation, not a guarantee about arbitrary networks.

## Captured results

- [Staging report](staging-report.json): `STAGING_PASSED` for amd64 and both actual archive hashes.
- `zarf init` completed using the staged init archive; `zarf package deploy` pushed nginx into the local registry and installed the workload.
- `kubectl -n zarf-demo rollout status deployment/airgap-web --timeout=120s`: `deployment "airgap-web" successfully rolled out`.
- Pod image: `127.0.0.1:31999/library/nginx:1.27-alpine-zarf-3793515731`.
- Container image ID: `127.0.0.1:31999/library/nginx@sha256:62223d644fa234c3a1cc785ee14242ec47a77364226f1c811d2f669f96dc2ac8`.
- A port-forward to the deployment returned HTTP 200 and the nginx welcome page. The [health report](health-report.json) recorded `HEALTH_CHECK_PASSED`. The readiness tool alone does not prove the endpoint belongs to Kubernetes; the port-forward and rollout were checked separately.

## Failures and limits

The first guest selected an IPv6 node address; the Zarf seed registry failed to pull from `[::1]`. A clean IPv4 guest initially started without a default route; Flannel exited because it couldn't infer an interface. Explicit `--node-ip=10.0.2.15 --cluster-cidr=10.42.0.0/16 --service-cidr=10.43.0.0/16 --flannel-iface=ens3` resolved that lab-specific issue. K3s regenerated the kubeconfig on restart, so a private copy was made for the VM's lab user.

Zarf warned that the workload package uses deprecated `v1alpha1` schema; migrate and test the schema before relying on newer versions. The test did not validate Flux, platform mirroring, resilience, upgrade behavior, or security hardening. The previous workplace/lab result described in the parent notes remains a separate self-reported run.
