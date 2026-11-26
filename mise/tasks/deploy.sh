#!/usr/bin/env bash
#MISE description="Deploy the OpenBao agent and bootstrap tool to public S3 bucket"
#USAGE flag "-e --env <env>" default="development" help="Target environment: development, staging, or production"
#MISE alias="d"
# SPDX-License-Identifier: MPL-2.0

# TODO: goreleaser
set -euo pipefail

# shellcheck disable=SC2154 # usage_env is injected by mise from #USAGE flags
case "${usage_env}" in
    development)
        BUCKET="keepsmith-downloads-development"
        SIGNING_KEY="75B62DDED29794704BCC44F702A80B4EBAAD55C7"
        ;;
    staging)
        BUCKET="keepsmith-downloads-staging"
        SIGNING_KEY="E24E01C08CEDDFF4F339E006E3B7DDAC62B9203E"
        ;;
    production)
        BUCKET="keepsmith-downloads"
        SIGNING_KEY=""  # TODO: generate and add production key
        ;;
    *)
        echo "Unknown environment: ${usage_env}" >&2
        exit 1
        ;;
esac

BUILD_TAGS="aws,openbao,${usage_env}"
LDFLAGS=$(mise/tasks/go_ldflags.sh)

go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/keepsmith-bootstrap ./cmd/openbao/aws-ec2/bootstrap
go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/keepsmith-agent ./cmd/agent

gpg --batch --yes --detach-sign \
    --armor \
    --local-user "$SIGNING_KEY" \
    --output tmp/keepsmith-bootstrap.sig \
    tmp/keepsmith-bootstrap

gpg --batch --yes --detach-sign \
    --armor \
    --local-user "$SIGNING_KEY" \
    --output tmp/keepsmith-agent.sig \
    tmp/keepsmith-agent

aws s3 cp tmp/keepsmith-bootstrap     "s3://${BUCKET}/bootstrap/keepsmith-bootstrap-linux-amd64-latest"
aws s3 cp tmp/keepsmith-bootstrap.sig "s3://${BUCKET}/bootstrap/keepsmith-bootstrap-linux-amd64-latest.sig"
aws s3 cp tmp/keepsmith-agent         "s3://${BUCKET}/agent/keepsmith-agent-linux-amd64-latest"
aws s3 cp tmp/keepsmith-agent.sig     "s3://${BUCKET}/agent/keepsmith-agent-linux-amd64-latest.sig"
aws s3 cp THIRD_PARTY_NOTICES.txt     "s3://${BUCKET}/bootstrap/keepsmith-bootstrap-linux-amd64-latest.THIRD_PARTY_NOTICES.txt"
aws s3 cp THIRD_PARTY_NOTICES.txt     "s3://${BUCKET}/agent/keepsmith-agent-linux-amd64-latest.THIRD_PARTY_NOTICES.txt"
