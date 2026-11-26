#!/usr/bin/env bash
#MISE description="Run as a specific stack, using certs in $KEEPSMITH_CERTS_PATH"
#MISE dir="{{config_root}}"
#USAGE arg "stack_id" help="The stack ID (UUID) to run as"
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

# shellcheck disable=SC2154 # injected by mise from #USAGE flags
KEEPSMITH_STACK_ID="${usage_stack_id}"
export KEEPSMITH_STACK_ID

KEEPSMITH_API_CA_CERT_PEM="$(cat "$KEEPSMITH_CERTS_PATH/api-ca.pem")"
export KEEPSMITH_API_CA_CERT_PEM

KEEPSMITH_MTLS_CLIENT_CERT_PEM="$(cat "$KEEPSMITH_CERTS_PATH/client-${usage_stack_id}.pem")"
export KEEPSMITH_MTLS_CLIENT_CERT_PEM

KEEPSMITH_MTLS_CLIENT_KEY_PEM="$(cat "$KEEPSMITH_CERTS_PATH/client-${usage_stack_id}-key.pem")"
export KEEPSMITH_MTLS_CLIENT_KEY_PEM

mise run agent_run
