#!/usr/bin/env bash
#MISE quiet=true
# SPDX-License-Identifier: MPL-2.0

# Outputs Go ldflags for stamping build info into the binary.
# Usage: go build -ldflags "$(mise/tasks/go_ldflags.sh)" ./cmd/...

set -euo pipefail

PKG="github.com/keepsmith/agent/internal/buildinfo"
GIT_SHA=$(git rev-parse --short=8 HEAD)
GIT_DIRTY=$(test -n "$(git status --porcelain)" && echo "true" || echo "false")

echo "-X ${PKG}.Version=0.0.0-dev -X ${PKG}.GitSHA=${GIT_SHA} -X ${PKG}.Dirty=${GIT_DIRTY}"
