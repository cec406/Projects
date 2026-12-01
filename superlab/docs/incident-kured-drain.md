# Incident analysis: stalled single-node Kured maintenance drain

**Observed:** 2026-12-01 (initial inventory)  
**Status:** Scheduling recovered on 2026-12-01; privileged OS reboot and Kured policy review remain open.  
**Initial impact:** Workload scheduling was disabled on the only K3s node; 20 pods were pending, including DNS, ingress, GitOps controllers, PostgreSQL, Gitea, monitoring, and Zarf admission webhooks. The Kubernetes API remained observable.

## Summary

During the initial read-only inventory of the existing lab server, the sole Kubernetes node was found cordoned (`Ready,SchedulingDisabled`). Rather than treating this as a stale manual cordon and running `kubectl uncordon`, log and object inspection showed an **active Kured maintenance drain** deadlocked against a `PodDisruptionBudget` (PDB) on the Zarf internal registry.

This is a classic single-node platform failure mode: automated OS patching (`kured`) collided with a zero-disruption single-replica budget (`minAvailable: 1`, `allowedDisruptions: 0`), leaving the cluster drained of core services while preventing the reboot from ever completing.

## Timeline (UTC)

- **2026-11-24:** Last host boot.
- **2026-11-25 10:01:** OS package updates created the reboot-required sentinel (kernel and libc updates). Kured acquired its lock on the node, cordoned the node, and began draining workloads.
- **2026-11-25 10:01 onward:** CoreDNS, Traefik, local-path provisioner, metrics-server, Flux controllers, PostgreSQL, Gitea, Grafana/Prometheus, Uptime Kuma, Trivy, and both Zarf webhook agents were evicted and entered `Pending` (`node(s) were unschedulable`).
- **2026-11-25 – 2026-12-01:** Kured continuously retried evicting the single-replica `zarf-docker-registry` pod, failing on every attempt because the registry's PDB allows zero disruptions.
- **2026-12-01, initial inventory:** Diagnosed the deadlock without changing cluster state.
- **2026-12-01, recovery:** Suspended the Kured HelmRelease and patched its DaemonSet node selector to match no nodes; confirmed zero Kured pods before uncordoning. The original lock, reboot-required flag and PDB were preserved. All six PVCs remained bound. DNS, Traefik, PostgreSQL, Gitea, Grafana and Flux root/source resumed.

## Root cause and compounding dependencies

1. **Automated drain vs. single-replica PDB:** Kured drains a node before rebooting. On a single-node cluster, any PDB requiring `minAvailable: 1` for a 1-replica Deployment permanently blocks eviction.
2. **In-cluster GitOps circular dependency:** Flux reconciles from the self-hosted Gitea instance, which depends on PostgreSQL, CoreDNS, and Traefik ingress. When those pods are evicted, Flux controllers cannot reconcile or self-heal.
3. **Fail-closed admission webhook outage:** Zarf admission webhooks are configured with `failurePolicy: Fail` while their endpoints are pending. Creating workloads in namespaces not marked to ignore Zarf can fail until the agents recover.
4. **Delete-reclaim local storage:** Six bound PVCs (including PostgreSQL, Gitea, and Uptime Kuma) use `local-path` persistent volumes with `Delete` reclaim policy, making destructive troubleshooting unsafe without verified backups.

## Why naive remediation fails

| Tempting shortcut | What actually happens |
| --- | --- |
| `kubectl uncordon <node>` | Races Kured's active drain loop; newly scheduled pods can be evicted again immediately. |
| Delete or relax the Zarf PDB immediately | Unblocks Kured's waiting drain and can trigger an **unscheduled immediate host reboot**, even outside the configured maintenance window. |
| Delete PVCs or namespaces to "reset" Flux | Permanently destroys local-path data because PV reclaim policy is `Delete`. |
| Push a Flux fix before recovery | Gitea, PostgreSQL, DNS, and ingress are pending, so the Git origin is unreachable; stale `Ready=True` conditions on Flux objects are not current. |

## Remaining maintenance

1. **Verify backups:** Local backup checks passed as recorded in the [operations log](operations.md), but Gitea's files and database were not captured atomically and no off-host copy or full restore was verified. Arrange recoverable off-host copies and an isolated restore test.
2. **Complete the pending OS reboot:** Use an approved maintenance window with console/SSH access and an operator with `sudo` (unavailable noninteractively during recovery). Before reboot, confirm Kured remains inactive. After reboot, check the new boot, storage health, K3s startup, node readiness, PVCs, dependencies, and current application observations.
3. **Prevent recurrence:** Do not blindly re-enable Kured. Review the original lock and reboot flag alongside the single-node topology and zero-disruption PDB; agree on controlled maintenance instead of assuming an unattended drain can succeed.
4. **Finish the separate GitOps repair:** The two-line Uptime Kuma fix rendered on a private branch but was not pushed. The child remains invalid while the previously applied app is running. Confirm the reviewed revision reconciles without unintended pruning once published.

## Endpoint observations

The standalone host console runs independently of K3s. At initial inspection, the host exporter returned `200` and three ingress-dependent checks timed out. After scheduling recovered and the Uptime Kuma endpoint changed from the redirecting root to `/dashboard`, all four configured HTTP checks returned `200`. This is not proof of authenticated workflows, data integrity, or sustained availability.
