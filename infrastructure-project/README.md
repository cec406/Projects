# Workplace Ubuntu infrastructure: services, security, and remote access

I built a workplace Ubuntu Server environment that brought field mapping, self-hosted applications, security tooling, and monitoring together. TAK supported ATAK and WinTAK clients; other services gave the team tools for source control, DNS, document handling, and navigating the environment. I bootstrapped Dockge with Docker Compose to manage containerized services.

Remote access included Tailscale with MagicDNS and a separate Cloudflare Tunnel access path protected by MFA, intended as an alternative when Tailscale was unavailable. The environment also included Starlink connectivity, a Cisco router, firewall services, and network-attached storage (NAS).

## Capabilities and tools

| Area | Tools and experience |
| --- | --- |
| Host and service management | Ubuntu Server, Docker Compose, Dockge, and multiple self-hosted services |
| Field and internal applications | TAK for ATAK/WinTAK, Gitea, Pi-hole, Stirling PDF, and Homarr |
| Security | Wazuh and CrowdSec, plus Nessus and Trivy in the environment |
| Monitoring | Prometheus and Grafana dashboards for infrastructure and service visibility |
| Remote access | Tailscale and MagicDNS; an alternative Cloudflare Tunnel path with MFA |
| Network and storage | Starlink, Cisco router, firewall services, and NAS |

## Scope and disclosure

This describes workplace infrastructure, **not a home lab**. It is a sanitized capability overview, not a configuration export or a complete inventory. It omits original hostnames, addresses, certificates, credentials, policies, and data. The two remote-access methods were separate access paths, not a claim of automatic failover or an independent internet connection. The description does not assert measured uptime, an outage-recovery result, or specific alerting and enforcement rules.

## Explore the project

- [Architecture and boundaries](architecture.md) — workplace capability map and how it differs from the example.
- [Operations](operations.md) — sample setup instructions and suggested operational checks, not a record of workplace procedures.
- [`compose.yaml`](compose.yaml) — a **separate, illustrative local-only example** running Gitea and Stirling PDF. It uses Compose directly, not Dockge, and does not reproduce the workplace deployment. No validation results are provided; it is not presented as production-ready.
