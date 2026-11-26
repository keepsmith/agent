#!/usr/bin/env bash
#MISE description="Setup local environment to run the agent"
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

mkdir -p tmp/local

# Generate CA private key
openssl genrsa -out tmp/local/ca.key 4096

# Generate CA certificate (valid for 10 years)
openssl req -new -x509 -days 3650 -key tmp/local/ca.key -out tmp/local/ca.crt \
  -subj "/C=US/ST=State/L=City/O=Organization/CN=Keepsmith CA"

echo "Generated ca.key and ca.crt"
