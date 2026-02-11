#!/usr/bin/env bash
#MISE description="Deploy the OpenBao agent and bootstrap tool to public S3 bucket"
#USAGE flag "-b --bucket <bucket>" default="stackforger-downloads-development" help="AWS bucket to upload the agent to"
#MISE alias="d"

# TODO: goreleaser
set -euo pipefail

BUILD_TAGS=aws,openbao
LDFLAGS=$(mise/tasks/go_ldflags.sh)

go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/stackforger-bootstrap ./cmd/openbao/aws-ec2/bootstrap
go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/stackforger-agent ./cmd/agent

# shellcheck disable=SC2154 # usage_bucket version is injected by mise from #USAGE flags
aws s3 cp tmp/stackforger-bootstrap "s3://${usage_bucket}/bootstrap/stackforger-bootstrap-linux-amd64-latest"
aws s3 cp tmp/stackforger-agent "s3://${usage_bucket}/agent/stackforger-agent-linux-amd64-latest"
