#!/usr/bin/env bash
#MISE description="Build the bootstrap tool"
#MISE alias="bb"
#MISE dir="{{config_root}}"

set -euo pipefail

# TODO: goreleaser
LDFLAGS=$(mise/tasks/go_ldflags.sh)
go build -tags aws,openbao -ldflags "$LDFLAGS" -o tmp/stackforger-bootstrap ./cmd/openbao/aws-ec2/bootstrap
