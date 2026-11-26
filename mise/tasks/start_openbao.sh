#!/usr/bin/env bash
#MISE description="Check if go.mod and go.sum are up-to-date"
#MISE dir="{{config_root}}/support/openbao"
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

mkdir -p tmp/data

docker build --no-cache -t openbao-dev .
docker run --rm -p 8200:8200 \
  -v "$(pwd)/tmp/data:/openbao/data" \
  --user "$(id -u):$(id -g)" \
  --name openbao-dev \
  --rm \
  openbao-dev
