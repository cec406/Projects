# Operations log and runbook

Times are UTC. This is a sanitized record; never publish private endpoint configuration, raw status output, credentials or backup artifacts.

## 2026-12-01 — Scheduling recovery and backups

- Initial read-only inventory found the sole node `Ready,SchedulingDisabled` during an active Kured drain. Twenty pods were pending, and the Zarf registry's disruption budget blocked eviction. See the [incident record](incident-kured-drain.md).
- Recovery suspended the Kured HelmRelease and patched the DaemonSet node selector to match no nodes. Zero Kured pods were confirmed **before** uncordoning. The original Kured lock, OS reboot-required flag and registry disruption budget were left intact. All six PVCs remained bound.
- DNS, Traefik, PostgreSQL, Gitea, Grafana, and the Flux root Kustomization and source resumed. The OS reboot remains pending: it needs `sudo`, which was unavailable noninteractively. Arrange an approved maintenance window with a privileged operator. Do not re-enable Kured blindly: the original lock, pending reboot and eviction constraint still need review.
- Backups captured native PostgreSQL custom-format dumps and globals, and an online SQLite backup for Uptime Kuma that passed `PRAGMA integrity_check`. A live Gitea file tar was captured; a quiesce attempt restarted the container, so the file tar and PostgreSQL dumps are **not an atomic Gitea backup**. Gitea returned HTTP `200` afterward. Dumps were decoded and checksums checked locally. An off-host copy and a full restore have not been verified.
- After recovery, the Kuma probe was changed from the redirecting `/` to the actual `/dashboard`. The console does not follow redirects. All four configured HTTP probes then returned `200`; this did not test authenticated workflows, writes, data correctness or sustained availability.

### Read-only follow-up

In the reviewed Kubernetes context, check fresh state rather than relying on old Ready conditions:

```sh
kubectl get nodes
kubectl get pods -A
kubectl get helmreleases -A
kubectl get daemonsets -A
kubectl get pvc,pv -A
kubectl get gitrepositories,kustomizations -A
kubectl get pdb -A
```

Before completing the privileged reboot, review recoverability and confirm Kured is still inactive. After reboot, verify the new boot, storage and node health, scheduling, core dependencies, application endpoints, and GitOps source independently. Review the lock, reboot flag and disruption policy with the operator before any Kured change. Never delete PVCs or relax the PDB just to clear an alert.

## 2026-12-01 — Uptime Kuma GitOps follow-up

The Uptime Kuma child Flux Kustomization still reports invalid YAML; the previously applied app is running. The two-line fix removes incorrectly indented `managed-by` entries from the Deployment selector and Service selector while retaining the pod-template label. The fix rendered successfully and is recorded as `14ec750` on a private maintenance branch. It was not pushed because the private origin requires authentication, and the fix has not reconciled. Review the rendered changes before any push because the child uses pruning and includes persistent resources. After approved publication, verify the applied revision, rollout, data and endpoint.

Example dry-run render in the private configuration checkout (substitute the actual cluster directory name for `NODE`):

```sh
flux build kustomization uptime-kuma \
  --path ./uptime-kuma \
  --kustomization-file ./clusters/NODE/uptime-kuma.yaml \
  --dry-run --in-memory-build
```

## 2026-12-01 — Standalone Docker console

The Docker console is independent of K3s. It initially showed HTTP `200` from the host exporter and timeouts for the three ingress-dependent checks. It now binds only to the host's Tailscale address on port `18080` with that exact authority in its Host allowlist. Access is HTTP inside the encrypted Tailnet; there is no app login. The four targets are configured only on the standalone host instance. The [Zarf-installed console](supply-chain.md) is a separate, empty-config deployment.

Host networking avoids a new Docker bridge on an overlapping address range. It shares the host network namespace and is not network isolation. The image runs as UID `10001` with a read-only root filesystem, all capabilities dropped, `no-new-privileges`, process/memory limits and a read-only configuration mount. The service restarts unless stopped; liveness does not establish dependency health.

### Access and routine checks

From an authorized Tailnet session, substitute the host's address for the placeholder:

```sh
TAILSCALE_ADDRESS='<host Tailscale address>'
BASE="http://${TAILSCALE_ADDRESS}:18080"
curl -fsS "$BASE/healthz"
curl -fsS "$BASE/api/status"
```

The status API may contain internal service links. On the host, inspect `docker ps --filter name=superlab-console` and `docker logs --tail 50 superlab-console` locally. `docker stop superlab-console` stops only the standalone console, and `docker start superlab-console` starts it again.

### Example host build and recreation

From an approved source checkout, with the reviewed `config.json` readable by UID `10001`, run tests (`python3 -m unittest discover -v`) and build `docker build -t superlab-console:local .`. After verifying the existing container name and retaining its last known-good image, stop and remove **only** `superlab-console`. With `TAILSCALE_ADDRESS` set as above and `CONFIG_PATH` set to the absolute path of the private config, recreate it:

```sh
docker run -d --name superlab-console --restart unless-stopped \
  --network host --read-only --cap-drop ALL \
  --security-opt no-new-privileges:true --pids-limit 64 --memory 192m \
  -e "SUPERLAB_BIND=$TAILSCALE_ADDRESS" -e SUPERLAB_PORT=18080 \
  -e "SUPERLAB_ALLOWED_HOSTS=${TAILSCALE_ADDRESS}:18080" \
  -e SUPERLAB_CONFIG=/config/config.json \
  -v "$CONFIG_PATH:/config/config.json:ro" \
  superlab-console:local
```

Recheck liveness and expected HTTP statuses after replacement. Recreate the container after atomically replacing the host config file, as a restart can retain the old single-file bind mount. Never include passwords or tokens in URLs or public examples.
