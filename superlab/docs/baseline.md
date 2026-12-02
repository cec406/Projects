# Starting baseline

Observed during initial inventory on 2026-12-01. This is a historical baseline, not current availability or production-readiness evidence. See the [operations log](operations.md) for the subsequent recovery and remaining gaps.

## Host and cluster

- Dell PowerEdge R630; Ubuntu 24.04 LTS; dual Xeon E5-2670 v3 CPUs (24 physical cores / 48 threads); approximately 503 GiB RAM.
- Four SSDs in software RAID 5 with a healthy array at the time of inspection; approximately 2.2 TiB usable root filesystem. RAID is not a backup.
- One K3s node using containerd, Flannel and local-path persistent volumes. Single-node failure and maintenance affect the entire cluster.
- Existing configuration and resources include Flux, Gitea, PostgreSQL, Traefik, Prometheus/Grafana, Uptime Kuma, Trivy Operator, Kured, and a Zarf demonstration. Some are managed through the existing GitOps repository. Do not infer that every listed service is currently operating.

## Findings requiring follow-up

- The sole node was cordoned during an active Kured maintenance drain. A disruption budget blocked eviction of the Zarf registry, and Kured continued retrying. CoreDNS, Traefik, GitOps controllers and many applications were pending. Uncordoning alone may race the active drain; removing the disruption constraint could cause a reboot. See the [operations log](operations.md).
- An existing Flux reconciliation reported malformed YAML in the Uptime Kuma manifest. Reconciliation status observed while controllers are unavailable may be stale.
- The default Docker bridge address range overlapped the LAN. The bridge was down when inspected. Do not introduce Docker bridge networking without addressing the overlap.
- The existing cluster has network listeners and ingress resources. Their actual reachability, authorization and firewall controls were not verified; review them before any public exposure.
- Stateful volumes use local-path storage. Independent backups, restore procedures, alert delivery and recovery objectives were not verified.
- The in-cluster Git server is itself a dependency of GitOps. Document an independent backup and recovery path before relying on it for cluster repair.

## Scope of this project

Superlab extends the existing platform; it does not claim to have authored, repaired or validated all of the components above. Keep private addresses, credentials, tokens, inventory exports and customer data out of the public repository. Additional findings and changes belong in the [operations log](operations.md).
