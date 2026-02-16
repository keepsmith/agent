#!/usr/bin/env bash
#MISE description="Run as a specific stack, using certs in $STACKFORGER_CERTS_PATH"
#MISE dir="{{config_root}}"
#USAGE arg "stack_id" help="The stack ID (UUID) to run as"

set -euo pipefail

# shellcheck disable=SC2154 # injected by mise from #USAGE flags
STACKFORGER_STACK_ID="${usage_stack_id}"
export STACKFORGER_STACK_ID

STACKFORGER_API_CA_CERT_PEM="$(cat "$STACKFORGER_CERTS_PATH/api-ca.pem")"
export STACKFORGER_API_CA_CERT_PEM

STACKFORGER_API_MTLS_CLIENT_CERT_PEM="$(cat "$STACKFORGER_CERTS_PATH/client-${usage_stack_id}.pem")"
export STACKFORGER_API_MTLS_CLIENT_CERT_PEM

STACKFORGER_API_MTLS_CLIENT_KEY_PEM="$(cat "$STACKFORGER_CERTS_PATH/client-${usage_stack_id}-key.pem")"
export STACKFORGER_API_MTLS_CLIENT_KEY_PEM

mise run agent_run
