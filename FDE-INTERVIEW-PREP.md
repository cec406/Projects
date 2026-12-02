# Forward-deployed engineering | Technical walkthrough preparation

This is a preparation guide, not a résumé or a claim of operational deployment. Use it to practice explaining the projects, tradeoffs, limitations, and decisions in your own words. Replace the prompts about personal experience with **your own verified details**; do not include sensitive systems, customer information, private configurations, or clearance specifics in public files.

## A two-minute introduction

Build your own short version around three points:

1. **Mission and people:** What kinds of users have you supported, what did they need, and why does dependable technology matter to them?
2. **Technical ownership:** Describe one workplace system you personally helped deploy or support. Explain the constraint, your contribution, how you knew it worked, and what you handed over.
3. **Show the evidence:** Offer to walk through the [TAK and private access capability map](infrastructure-project/architecture.md), [K3s incident](superlab/docs/incident-kured-drain.md), or a synthetic Go/C++ lab. Make the difference between workplace work and lab work explicit.

## Four technical walkthroughs

| Example | Suggested discussion | Be precise about |
| --- | --- | --- |
| [TAK and private field services](infrastructure-project/) | What was already present, what you configured, how private access was intended to help users, and how you worked with the team. | The public material is a capability map; do not infer exact topology, client tests, or customer outcomes that were not recorded. |
| [Superlab incident](superlab/docs/incident-kured-drain.md) | How the blocked Kured drain and disruption budget interacted; why uncordoning or deleting storage without investigation could make the situation worse. | 20 **pods** were pending, six PVCs remained bound, and four configured HTTP checks returned 200. The OS reboot and off-host restore remained open. |
| [CoT Edge Gateway](cot-edge-gateway/) | Go, TCP/UDP framing, validating CoT XML, REST/gRPC boundaries, queue capacity, retry and failure visibility. | Synthetic events and loopback tests; delivery is at-least-once, not exactly-once; TCP/UDP sends have no ingress acknowledgement; no production authentication or certified ATAK integration. |
| [MAVLink Telemetry Replay](mavlink-replay/) | C++20 stream parsing, incomplete frames, CRC checking, sequence-gap estimation, malformed input, independently generated vectors, and tests. | A documented subset of MAVLink v2; unknown messages are not CRC-verified, signatures are not authenticated, and no physical UAS was tested. |

## Operator and stakeholder questions to practice

- How did you learn what the user actually needed? What did you observe, and what feedback changed your plan?
- When a system was down, how did you keep people informed? What did you own, and when did you bring in someone else?
- What would an operator see when connectivity is lost? What happens after reconnect, restart, or an unsuccessful write?
- How would you hand over a system to someone who did not build it? What would you leave in a runbook, and how would you verify they can operate it?
- What did you **not** test? How would you validate it safely with an authorized user, representative hardware, and a scoped network?

Use real, sanitized examples when available. If a user-feedback story or result is not documented yet, prepare it offline with accurate context rather than inventing one for the portfolio.

## Technical questions to prepare

- Explain REST versus gRPC, Protobuf compatibility, deadlines, retries, idempotency, and the difference between an accepted local write and upstream delivery.
- Explain a bounded queue, backpressure, crash recovery, duplicate events, and why acknowledgements can be lost.
- Trace a binary MAVLink frame, a partial read, checksum validation, and why sequence gaps are only an estimate.
- Walk through DNS, TCP, TLS certificates, HTTP status codes, proxies, and which checks can be performed without external internet access.
- Explain container images, K3s scheduling, persistent volumes, disruption budgets, image provenance, and what a disconnected deployment does—and does not—prove.
- For the Go and C++ samples, practice reading and modifying the code, running the tests, and explaining at least one bug or failure mode rather than only listing features.

## Application hygiene

- Tailor the résumé to each role using truthful dates, responsibilities, personal contributions, and scope. A portfolio project is not a substitute for required years of experience or a specific clearance level.
- The portfolio currently states an active DoD clearance and Security+. Verify the current status before applying; disclose clearance details only through appropriate channels and as requested by the employer.
- Prepare a user-facing story and an engineering-focused story for the same project. Quantify results only when you can explain the source and what the number actually counts.
- Review the relevant project README and test results immediately before an interview; reproduce the demo locally if possible.

Start with the [15-minute reviewer's guide](FDE-WALKTHROUGH.md) or the [live portfolio](https://grizzlyse.com/portfolio/).
