# Forward-deployed engineering | Reviewer's guide

This guide connects the portfolio to the work an engineer does before, during, and after a field deployment. It separates workplace experience from synthetic engineering labs and browser demonstrations. See the [live portfolio](https://grizzlyse.com/portfolio/) for the full context, or use the [interview preparation guide](FDE-INTERVIEW-PREP.md) to practice explaining the work and its boundaries.

## 15-minute review

| Time | Work sample | What to look for |
| --- | --- | --- |
| 0–3 min | [TAK and private field services](infrastructure-project/architecture.md) | How workplace services, private access, storage, and network constraints fit together. This is a public capability map, not a live configuration export. |
| 3–6 min | [Disconnected K3s validation](k3s-airgap-gitops-platform/validation.md) | A packaged workload, its local registry, rollout verification, and the boundary between the executed lab and the separate Flux reference. |
| 6–9 min | [CoT Edge Gateway](cot-edge-gateway/) | Synthetic Cursor-on-Target parsing, REST/gRPC integration, bounded persistence, and outage/recovery behavior. Inspect the tests and report methodology rather than assuming a live operational deployment. |
| 9–12 min | [MAVLink Telemetry Replay](mavlink-replay/) | Synthetic binary telemetry, incremental stream framing, corruption diagnostics, supported-message boundaries, and replay tests. This is not a flight controller or a hardware validation. |
| 12–15 min | [Release Board browser demo](https://grizzlyse.com/release-board/?demo=1) and [Node source](release-board/) | Record evidence against a draft release, inspect a readiness gate, and review the API, local persistence, stale-write handling, and test coverage. The demo uses fictional browser-local records. |

For a pre-deployment dependency assessment, run the Go [Site Survey](site-survey/) against its synthetic loopback fixture and review the [redacted sample report](https://grizzlyse.com/site-survey/example.html). For incident recovery, see the [Superlab maintenance incident](superlab/docs/incident-kured-drain.md). For another disconnected telemetry design, inspect the synthetic Python [Field Relay](field-relay/) and its outage/replay rehearsal. For implementation and handoff depth, compare the Python [blocked and passing readiness reports](edge-readiness/) and the synthetic [GrizzWorks migration rehearsal](grizzworks-migration/). For additional language samples, inspect the Go [Field Journal](field-journal/) and C++ [Stock Reconcile](stock-reconcile/).

## Field engineering questions these samples explore

1. **What does the operator need?** Start from the actual workflow, ownership, connectivity, and existing infrastructure—not a preferred tech stack.
2. **What can run at the site?** Stage packages and dependencies, define architecture and hardware assumptions, and test disconnected behavior separately from cloud access.
3. **How does it integrate?** Define protocol boundaries, validate incoming data, make retries and duplicate handling explicit, and preserve observability when dependencies are unavailable.
4. **How do you know it works?** Reproduce failure and recovery with synthetic fixtures, run tests, report the environment and method for measured results, and distinguish simulations from deployed systems.
5. **Who operates it afterward?** Document the startup, health checks, persistence limits, backup, recovery path, security assumptions, and acceptance criteria.

## Scope and security

The workplace integration write-up intentionally omits private configurations and data. The Go CoT and C++ MAVLink projects are **independent synthetic labs**; they are not certified integrations, military deployments, proof of hardware flight testing, or claims of integration with a commercial vendor. Their local diagnostic services are not a substitute for production authentication, transport security, network controls, or operational approval. Follow each project's README for its exact protocol and security limitations.
