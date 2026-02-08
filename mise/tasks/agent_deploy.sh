#!/usr/bin/env bash
#MISE description="Deploy the agent to public S3 bucket"
#USAGE flag "-v --version <version>" default="latest" help="Agent version string"
#USAGE flag "-b --bucket <bucket>" default="stackforger-downloads-development" help="AWS bucket to upload the agent to"
#MISE alias="da"

set -euo pipefail

# TODO: goreleaser
export GOOS=linux
export GOARCH=amd64
go build -tags aws,openbao -o /tmp/stackforger-agent-linux-amd64 ./cmd/agent

# shellcheck disable=SC2154 # usage_bucket and usage_version are injected by mise from #USAGE flags
aws s3 cp /tmp/stackforger-agent-linux-amd64 "s3://${usage_bucket}/agent/stackforger-agent-linux-amd64-${usage_version}"
