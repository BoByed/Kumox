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
TMP_BODY="$(mktemp)"
TMP_ERR="$(mktemp)"
trap 'rm -f "$TMP_BODY" "$TMP_ERR"' EXIT

for attempt in $(seq 1 30); do
  HTTP_CODE="$(curl -sS --max-time 5 -o "$TMP_BODY" -w "%{http_code}" -X POST "$KUMOX_URL" \
    -H "Content-Type: application/json" \
    -H "X-Bootstrap-Secret: $BOOTSTRAP_SECRET" \
    -d "{\"hostname\":\"$HOSTNAME\"}" 2>"$TMP_ERR" || echo "000")"

  if [ "$HTTP_CODE" = "200" ]; then
    APISERVER="$(jq -r '.apiserver' "$TMP_BODY")"
    TOKEN="$(jq -r '.token' "$TMP_BODY")"
    CA_HASH="$(jq -r '.ca_cert_hash' "$TMP_BODY")"

    if [ -n "$TOKEN" ] && [ "$TOKEN" != "null" ]; then
      echo "Joining Kubernetes cluster at $APISERVER as $HOSTNAME..."
      kubeadm join "$APISERVER" \
        --token "$TOKEN" \
        --discovery-token-ca-cert-hash "$CA_HASH" \
        --node-name "$HOSTNAME" \
        --ignore-preflight-errors=SystemVerification
      exit 0
    fi
    echo "Unexpected 200 payload from $KUMOX_URL: $(cat "$TMP_BODY")" >&2
  elif [ "$HTTP_CODE" = "000" ]; then
    echo "Waiting for Kumox bootstrap (attempt $attempt/30): curl error: $(tr '\n' ' ' < "$TMP_ERR")" >&2
  else
    echo "Waiting for Kumox bootstrap (attempt $attempt/30): HTTP $HTTP_CODE: $(tr '\n' ' ' < "$TMP_BODY")" >&2
  fi

  sleep 3
done

echo "Error: Failed to bootstrap node $HOSTNAME after 30 attempts" >&2
exit 1
