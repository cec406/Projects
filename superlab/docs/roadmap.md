# Roadmap

The private host console, scheduling recovery, and a connected-cluster Zarf install were verified on 2026-12-01. See the [operations log](operations.md) and [release evidence](supply-chain.md). Remaining work:

1. **Maintenance:** Complete the pending privileged OS reboot in an approved window and verify host, storage and cluster recovery. Review Kured and the single-replica PDB together before enabling unattended drains.
2. **GitOps:** Publish the rendered Uptime Kuma fix through normal private review, verify the actual reconciled revision and rollout, and demonstrate rollback. Document how to bootstrap when the self-hosted Git service is unavailable.
3. **Resilience:** Copy validated backups off-host, take a coordinated Gitea database/files backup, and perform and time isolated restores.
4. **Security:** Review reachability and authorization for shared access, and establish a rescan, update and signing cadence.
5. **Observability:** Build on the verified empty-config Prometheus scrape, add authenticated workflow checks and test alert delivery. Four successful HTTP probes are not workflow verification.
6. **Delivery:** Exercise the bundle in a fully isolated environment; review the Trivy action update and rerun the workflow on GitHub after publication.
