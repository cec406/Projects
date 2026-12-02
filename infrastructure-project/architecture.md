# Architecture and boundaries

## Workplace environment

This capability map summarizes the workplace environment; it is not an exact topology, complete inventory, or configuration export.

- **Host and service management:** Ubuntu Server, with Docker Compose used to start Dockge and manage containerized services.
- **Applications:** TAK server for ATAK and WinTAK clients, Gitea, Pi-hole, Stirling PDF, Homarr, and other self-hosted services.
- **Security tooling:** Wazuh, CrowdSec, Nessus, and Trivy were part of the environment.
- **Monitoring and dashboards:** Prometheus and Grafana provided infrastructure and service visibility.
- **Network and storage:** Starlink connectivity, a Cisco router, firewall services, and network-attached storage (NAS).
- **Remote access:** Tailscale and MagicDNS supported named access to resources. A separate Cloudflare Tunnel access path used MFA and served as an alternative when Tailscale was unavailable.

The access paths are described by purpose, not as an exact traffic diagram. They may share dependencies such as internet connectivity; this is not a claim of automatic failover, uninterrupted access, or successful recovery from a specific outage. MagicDNS provides names; it does not itself grant access. MFA and access controls apply according to their actual configuration, which is not reproduced here.

The map does not specify routing, firewall rules, placement of individual components, detailed data flows, dashboards, alert rules, or identities. CrowdSec can detect suspicious activity and block IPs when an appropriate enforcement component is configured; its presence alone does not establish that enforcement is active. No original server certificates, addresses, rules, data, or private configuration are included here.

## Separate local Compose example

```text
Browser on Docker host
  ├─ 127.0.0.1:3000 → Gitea → named data volume
  └─ 127.0.0.1:8080 → Stirling PDF → config and storage volumes
```

The example uses Compose directly and contains only these two independent services. It does not set up Dockge, TAK, Tailscale, Cloudflare Tunnel, MFA, Pi-hole, the security and monitoring tools, NAS, or network routing. Image versions must be selected and staged separately; no validation results are provided.

Ports bind to host loopback, not the LAN or tailnet. Loopback does not protect the applications from other users or processes on the same host. Shared access requires a separately designed access path, authorization, and appropriate transport security. See [Operations](operations.md) for setup and limitations.
