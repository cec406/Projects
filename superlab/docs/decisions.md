# Engineering decisions

## 2026-12-01 — Extend rather than replace

**Context:** The host already has a K3s cluster, GitOps resources, stateful workloads, monitoring and an air-gap demonstration. The only node was observed cordoned, so resource presence does not establish service availability.

**Decision:** Inventory and preserve the existing environment; build a small operator-facing component alongside it instead of reinstalling or replacing the cluster. Treat recovery and operational maturity as separate, evidence-driven work.

**Trade-off:** The architecture initially inherits the existing single-node failure domain and the unknown operational history of the cluster. A clean-room rebuild might be simpler to reason about, but could destroy useful services or data.

## 2026-12-01 — Private-first access

**Context:** Operational status and internal addresses should not be exposed on the public internet. The console itself has no authentication.

**Decision:** Keep loopback as the application default. For the standalone Docker deployment, bind only to the host's Tailscale address on port `18080` and add that exact authority to the Host allowlist. The separate Kubernetes instance is ClusterIP-only with no ingress and no probe targets. Live endpoint configuration stays on the server.

**Trade-off:** The standalone deployment relies on access controls for the encrypted Tailnet. HTTP does not provide application-layer TLS, and the Host allowlist does not authenticate a user. The Kubernetes instance has a separate access path via authorized port-forward. Neither configuration secures unrelated services.

## 2026-12-01 — Honest service checks

**Context:** A dashboard showing fabricated green indicators would be misleading and an arbitrary URL probe would create a server-side request-forgery surface.

**Decision:** The operator chooses a bounded list of HTTP endpoints in server-side configuration; the console checks those endpoints and reports real outcomes. Browser users cannot choose the probe destinations.

**Trade-off:** Availability is only as meaningful as the configured endpoint and its expected response. The configuration is trusted and should be protected; a simple check is not proof of functional correctness or security.
