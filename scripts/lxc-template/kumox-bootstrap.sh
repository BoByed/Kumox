#!/usr/bin/env bash
set -euo pipefail

# Pull-based Kubernetes Worker Bootstrap Script for Proxmox LXC Template
# Embedded inside /usr/local/bin/kumox-bootstrap.sh before converting container to template.

KUMOX_URL="${KUMOX_URL:-http://[KUMOX_IP_ADDRESS]/api/internal/bootstrap}"
BOOTSTRAP_SECRET="${BOOTSTRAP_SECRET:-CHANGE_ME_BOOTSTRAP_SECRET}"
HOSTNAME="$(hostname)"

# Ensure /dev/kmsg exists inside unprivileged/nested Proxmox LXC (required by kubelet)
if [ ! -e /dev/kmsg ]; then
  ln -s /dev/console /dev/kmsg
fi

# Retry requesting one-time bootstrap token from Kumox Controller
for attempt in $(seq 1 30); do
  RESP="$(curl -fsS -X POST "$KUMOX_URL" \
    -H "Content-Type: application/json" \
    -H "X-Bootstrap-Secret: $BOOTSTRAP_SECRET" \
    -d "{\"hostname\":\"$HOSTNAME\"}" 2>/dev/null || true)"

  if [ -n "$RESP" ]; then
    APISERVER="$(echo "$RESP" | jq -r '.apiserver')"
    TOKEN="$(echo "$RESP" | jq -r '.token')"
    CA_HASH="$(echo "$RESP" | jq -r '.ca_cert_hash')"

    if [ -n "$TOKEN" ] && [ "$TOKEN" != "null" ]; then
      echo "Joining Kubernetes cluster at $APISERVER as $HOSTNAME..."
      kubeadm join "$APISERVER" \
        --token "$TOKEN" \
        --discovery-token-ca-cert-hash "$CA_HASH" \
        --node-name "$HOSTNAME"
      exit 0
    fi
  fi

  echo "Waiting for Kumox bootstrap authorization (attempt $attempt/30)..."
  sleep 3
done

echo "Error: Failed to bootstrap node $HOSTNAME after 30 attempts" >&2
exit 1
