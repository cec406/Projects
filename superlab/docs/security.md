# Security model

## What is protected

The console reveals service names, endpoint status, and potentially links to internal applications. Its configuration and output are operational data. The application defaults to loopback, but the standalone Docker instance uses the host's Tailscale address on port `18080` and explicitly allows that Host authority. The application serves HTTP inside the encrypted Tailnet; **there is no application login or TLS termination at the console**. Do not expose it directly to the internet or an untrusted network.

## Threats and controls

| Threat | Control | Remaining risk |
| --- | --- | --- |
| Untrusted user reaches the dashboard | The standalone console binds to the host's Tailscale address and checks the exact Host authority. The Kubernetes console has a ClusterIP service, no ingress, and port-forward access governed by Kubernetes RBAC. | Network access is not application authentication; an authorized network client can supply the correct Host header. This does not secure the rest of the lab. |
| Browser user makes the server probe arbitrary systems | Probe destinations come from operator-owned server configuration, not an HTTP request parameter. | A malicious or compromised operator/configuration can still target services the server can reach. Protect configuration and do not accept config from untrusted sources. |
| Misleading status | Report the result of the configured endpoint check and handle failures; do not invent a health result. | An HTTP success does not establish end-to-end function, authorization, data integrity, or absence of vulnerabilities. |
| Injection via service metadata | Treat names and links as untrusted when rendering; test hostile input. | Configuration remains trusted for networking. Review any new rendering or URL-handling code. |
| Secret leakage | Do not store credentials or sensitive query strings in endpoint URLs; keep real configuration out of the public repo. | Status, logs, browser history or copied screenshots can disclose internal topology. Review before publishing. |
| Compromise of an existing platform service | Keep the new console separate from cluster administration and credentials. | No comprehensive access, patching, firewall, supply-chain or backup assessment has yet been completed. |

## Before increasing exposure

Define the intended audience and network path; add an appropriate authenticated access layer with TLS; review authorization, rate limits and logs; audit existing Kubernetes ingress and host firewall rules; and test the controls from outside the trusted network. Do not treat `nip.io`, a private address, a dashboard or this document as an access-control mechanism.

## Reporting issues

Keep exploit details, host addresses and credentials out of public issues. Contact the lab owner privately and include enough sanitized detail to reproduce the problem.
