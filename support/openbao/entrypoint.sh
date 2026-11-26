#!/bin/sh
# SPDX-License-Identifier: MPL-2.0

set -eu

export BAO_ADDR=http://127.0.0.1:8200
INIT_FILE="/openbao/data/.init"

# Start server in background
bao server -config=/openbao/config/config.hcl &
SERVER_PID=$!

# Wait for server to be ready (exit code 2 = sealed, 0 = unsealed, both mean ready)
echo "Waiting for OpenBao to start..."
sleep 2
while true; do
  rc=0
  bao status >/dev/null 2>&1 || rc=$?
  if [ $rc -eq 0 ] || [ $rc -eq 2 ]; then
    break
  fi
  sleep 1
done

echo "OpenBao is ready (sealed)"

# Check if already initialized
STATUS_JSON=$(bao status -format=json 2>/dev/null || true)
echo "Status: $STATUS_JSON"

if echo "$STATUS_JSON" | jq -e '.initialized == false' >/dev/null 2>&1; then
  echo "Initializing OpenBao..."
  INIT_OUTPUT=$(bao operator init -key-shares=1 -key-threshold=1 -format=json)

  UNSEAL_KEY=$(echo "$INIT_OUTPUT" | jq -r '.unseal_keys_b64[0]')
  ROOT_TOKEN=$(echo "$INIT_OUTPUT" | jq -r '.root_token')

  if [ -z "$UNSEAL_KEY" ] || [ -z "$ROOT_TOKEN" ]; then
    echo "Failed to parse init output:"
    echo "$INIT_OUTPUT"
    exit 1
  fi

  echo "$UNSEAL_KEY" > "$INIT_FILE"

  echo "Unsealing..."
  bao operator unseal "$UNSEAL_KEY"

  sleep 2

  echo "Creating hunter2 token..."
  BAO_TOKEN="$ROOT_TOKEN" bao token create -id="hunter2" -policy=root

  echo "============================================"
  echo "OpenBao initialized!"
  echo "Root token: hunter2"
  echo "============================================"
elif [ -f "$INIT_FILE" ]; then
  echo "Already initialized, unsealing..."
  UNSEAL_KEY=$(cat "$INIT_FILE")
  bao operator unseal "$UNSEAL_KEY"
  echo "============================================"
  echo "OpenBao unsealed!"
  echo "Root token: hunter2"
  echo "============================================"
else
  echo "============================================"
  echo "ERROR: Initialized but no unseal key found!"
  echo "Delete tmp/local/data/* and restart."
  echo "============================================"
  exit 1
fi

wait $SERVER_PID
