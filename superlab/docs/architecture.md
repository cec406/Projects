# Architecture and boundaries

## Existing environment

The starting point is a single Ubuntu server running K3s with a local-path storage provisioner. It already has manifests and cluster resources for Flux, Traefik, Gitea, PostgreSQL, Prometheus/Grafana, Uptime Kuma, Trivy Operator, Kured, and a Zarf example. These are **existing lab components**, not all newly built for this project. A resource existing in Kubernetes does not prove its service is working.

On the initial inventory, the only node was cordoned and many workloads were pending. See [operations](operations.md) for the current record. This is not a highly available cluster: the node, storage, ingress and self-hosted Git service are shared failure domains. In particular, depending on an in-cluster Git server for cluster configuration creates a bootstrap/recovery dependency.

## Operator console

The console is a separate, deliberately small service for looking at configured HTTP endpoints. Its server reads a local allowlist; browser visitors cannot submit arbitrary probe URLs. A failed check is reported as a failure rather than inferred to mean that the whole underlying application is unavailable. An HTTP check alone cannot establish data integrity, authenticated workflows, or security posture.

```text
  Operator -- encrypted Tailnet (HTTP) --> standalone Docker console
                                               |
                                               +--> four configured HTTP checks

  Operator -- Kubernetes port-forward --> separate K3s console
                                          ClusterIP only; empty config; deny egress

  Existing K3s: Flux / Git --> workloads --> local-path storage
                       Traefik / monitoring / security tools
```

The console is not a replacement for Prometheus, alerting, authentication, backups, or Kubernetes health monitoring. The diagram represents responsibilities, not a claim of high availability or an air-gapped platform.

## Trust and security boundaries

- The application default is loopback-only. The standalone host deployment instead binds specifically to its Tailscale address on port `18080` and has its own exact Host allowlist entry. The encrypted Tailnet protects transport; the HTTP console has no application login or authorization layer.
- Service targets are operator-controlled configuration, not user input. Treat the configuration as trusted: a malicious operator can configure internal targets, and the probes can reach whatever the host network can reach.
- The console reports availability information and provides links. URLs and names should not contain credentials, tokens, customer data, or sensitive query parameters; do not publish private endpoint configuration.
- The Kubernetes console runs in a `restricted` namespace as UID `10001`, with a ClusterIP service, no ingress and deny egress. Its default empty configuration is intentional. Port-forward status and metrics showed zero configured services; a healthy Prometheus target confirms scraping, not real service probes. Separate [network-policy smoke checks](supply-chain.md) covered two denied connections, not every possible path.
- Existing ingress, node ports, Kubernetes API and exporters require their own network access review. Securing console access does **not** secure those services.
- Containers are a useful isolation layer, not a complete security boundary. Image and dependency provenance, patching, host privilege and network policy still matter.

## Next engineering steps

Complete the pending OS reboot and assess the single-node maintenance policy, exercise off-host backups and isolated restores, audit existing network exposure, and confirm a reviewed GitOps change reconciles and can be rolled back. See the [roadmap](roadmap.md) for delivery and observability follow-up.
