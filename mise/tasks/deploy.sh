#!/usr/bin/env bash
#MISE description="Deploy the OpenBao agent and bootstrap tool to public S3 bucket"
#USAGE flag "-e --env <env>" default="development" help="Target environment: development, staging, or production"
#MISE alias="d"

# TODO: goreleaser
set -euo pipefail

# shellcheck disable=SC2154 # usage_env is injected by mise from #USAGE flags
case "${usage_env}" in
    development)
        BUCKET="stackforger-downloads-development"
        SIGNING_KEY="75B62DDED29794704BCC44F702A80B4EBAAD55C7"
        ;;
    staging)
        BUCKET="stackforger-downloads-staging"
        SIGNING_KEY="E24E01C08CEDDFF4F339E006E3B7DDAC62B9203E"
        ;;
    production)
        BUCKET="stackforger-downloads"
        SIGNING_KEY=""  # TODO: generate and add production key
        ;;
    *)
        echo "Unknown environment: ${usage_env}" >&2
        exit 1
        ;;
esac

BUILD_TAGS="aws,openbao,${usage_env}"
LDFLAGS=$(mise/tasks/go_ldflags.sh)

go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/stackforger-bootstrap ./cmd/openbao/aws-ec2/bootstrap
go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/stackforger-agent ./cmd/agent

gpg --batch --yes --detach-sign \
    --armor \
    --local-user "$SIGNING_KEY" \
    --output tmp/stackforger-bootstrap.sig \
    tmp/stackforger-bootstrap

gpg --batch --yes --detach-sign \
    --armor \
    --local-user "$SIGNING_KEY" \
    --output tmp/stackforger-agent.sig \
    tmp/stackforger-agent

aws s3 cp tmp/stackforger-bootstrap     "s3://${BUCKET}/bootstrap/stackforger-bootstrap-linux-amd64-latest"
aws s3 cp tmp/stackforger-bootstrap.sig "s3://${BUCKET}/bootstrap/stackforger-bootstrap-linux-amd64-latest.sig"
aws s3 cp tmp/stackforger-agent         "s3://${BUCKET}/agent/stackforger-agent-linux-amd64-latest"
aws s3 cp tmp/stackforger-agent.sig     "s3://${BUCKET}/agent/stackforger-agent-linux-amd64-latest.sig"
