#!/usr/bin/env bash
#MISE description="Build the agent"
#MISE alias="b"
#MISE dir="{{config_root}}"

set -euo pipefail

# TODO: goreleaser
LDFLAGS=$(mise/tasks/go_ldflags.sh)
go build -tags "$BUILD_TAGS" -ldflags "$LDFLAGS" -o tmp/stackforger-agent ./cmd/agent
