#!/usr/bin/env bash
#MISE description="Deploy the OpenBao bootstrap tool to public S3 bucket"
#USAGE flag "-v --version <version>" default="latest" help="Bootstrap version string"
#USAGE flag "-b --bucket <bucket>" default="stackforger-downloads-development" help="AWS bucket to upload the binary to"
#MISE alias="db"

set -euo pipefail

# TODO: goreleaser
export GOOS=linux
export GOARCH=amd64
go build -tags aws,openbao -o /tmp/stackforger-bootstrap-linux-amd64 ./cmd/openbao/aws-ec2/bootstrap

# shellcheck disable=SC2154 # usage_bucket and usage_version are injected by mise from #USAGE flags
aws s3 cp /tmp/stackforger-bootstrap-linux-amd64 "s3://${usage_bucket}/bootstrap/stackforger-bootstrap-linux-amd64-${usage_version}"
