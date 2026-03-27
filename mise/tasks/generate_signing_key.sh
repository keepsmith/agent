#!/usr/bin/env bash
#MISE description="Generate a GPG key for signing Stackforger binaries, suitable for development and staging keys."
#USAGE flag "-e --env <env>" default="development" help="Environment name to embed in the key"

set -euo pipefail

# shellcheck disable=SC2154 # usage_env is injected by mise from #USAGE flags
cat << EOF > /tmp/gpg-batch.conf
%no-protection
Key-Type: eddsa
Key-Curve: Ed25519
Name-Real: Stackforger Signing Key (${usage_env})
Name-Email: mail@stackforger.com
Expire-Date: 2y
%commit
EOF

gpg --batch --generate-key /tmp/gpg-batch.conf

KEY_ID=$(gpg --list-keys --with-colons mail@stackforger.com | awk -F: '/^pub/{print $5}' | tail -1)

echo "Public key:"
echo

gpg --armor --export "$KEY_ID"

echo
echo "Private key:"
echo

gpg --armor --export-secret-keys "${KEY_ID}"
