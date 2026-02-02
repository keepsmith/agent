#!/usr/bin/env bash
#MISE description="Check if go.mod and go.sum are up-to-date"

set -euo pipefail
docker run \
  --rm \
  --name openbao-dev \
  --network host \
  --env BAO_DEV_ROOT_TOKEN_ID=hunter2 \
  openbao/openbao
