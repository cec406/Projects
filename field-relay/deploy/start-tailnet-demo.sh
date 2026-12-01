#!/usr/bin/env bash
# Start the private, synthetic demonstration on an operator's Tailscale host.
# This script creates containers; read docs/operations.md and inspect it first.
set -euo pipefail

root=${FIELD_RELAY_HOME:-"$HOME/field-relay"}
image=${FIELD_RELAY_IMAGE:-field-relay:local}
port=18081
test -d "$root/data" && test -d "$root/simulation" && test -f "$root/token" || {
    echo "Create private data/ and simulation/ directories and a mode-600 token first." >&2; exit 1;
}
test "$(stat -c %a "$root/token")" = 600 || { echo "Token must be mode 600." >&2; exit 1; }
docker image inspect "$image" >/dev/null
for name in field-relay-hub field-relay-simulator; do
    if docker container inspect "$name" >/dev/null 2>&1; then
        echo "Container $name already exists; refusing to replace it." >&2
        exit 1
    fi
done
ip=$(tailscale ip -4)
test -n "$ip"
dns=$(tailscale status --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["Self"]["DNSName"].rstrip("."))')
test -n "$dns"
short=${dns%%.*}
# Test that the actual address/port can be bound. This cannot account for all
# packet forwarding rules; the operator must also review firewall/Tailnet ACLs.
python3 - "$ip" "$port" <<'PY'
import socket, sys
with socket.socket() as s:
    s.bind((sys.argv[1], int(sys.argv[2])))
PY
uid=$(id -u)
gid=$(id -g)
created_hub=0
rollback() {
    if test "$created_hub" = 1; then
        docker rm -f field-relay-hub >/dev/null 2>&1 || true
    fi
}
trap rollback EXIT

docker run -d --name field-relay-hub --restart unless-stopped --network host \
    --user "$uid:$gid" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --pids-limit 128 --memory 384m --cpus 2 --log-opt max-size=10m --log-opt max-file=3 \
    -e "FIELD_RELAY_BIND=$ip" -e "FIELD_RELAY_PORT=$port" \
    -e "FIELD_RELAY_ALLOWED_HOSTS=$ip:$port,$short:$port,$dns:$port" \
    -e FIELD_RELAY_DB=/data/hub.db -e FIELD_RELAY_TOKEN_FILE=/run/field-relay/token \
    -e FIELD_RELAY_MAX_EVENTS=300000 -e FIELD_RELAY_MAX_ASSETS=100 \
    --mount "type=bind,src=$root/data,dst=/data" \
    --mount "type=bind,src=$root/token,dst=/run/field-relay/token,readonly" \
    "$image" >/dev/null
created_hub=1

docker run -d --name field-relay-simulator --restart unless-stopped --network host --no-healthcheck \
    --user "$uid:$gid" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --pids-limit 64 --memory 192m --cpus 1 --log-opt max-size=10m --log-opt max-file=3 \
    -e "FIELD_RELAY_HUB=http://$ip:$port" -e FIELD_RELAY_TOKEN_FILE=/run/field-relay/token \
    -e FIELD_RELAY_SIM_DIR=/data -e FIELD_RELAY_SIM_INTERVAL=20 \
    -e FIELD_RELAY_SIM_OFFLINE_TICKS=2 -e FIELD_RELAY_SIM_ONLINE_TICKS=4 \
    -e FIELD_RELAY_SIM_MAX_PENDING=1000 \
    --mount "type=bind,src=$root/simulation,dst=/data" \
    --mount "type=bind,src=$root/token,dst=/run/field-relay/token,readonly" \
    "$image" python simulate.py >/dev/null
trap - EXIT
printf 'Synthetic fleet started. Open http://%s:%s/ from an authorized Tailnet device.\n' "$short" "$port"
