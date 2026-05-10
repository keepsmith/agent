#!/bin/bash
#MISE description="Check formatting of .go files, print unformatted files and exit non-zero if any found"

set -euo pipefail

out=$(find . -name '*.go' -not -path './internal/generated/*' -print0 | xargs -0 go tool goimports -l -local github.com/stackforger)
if [ -n "$out" ]; then
    echo "Inconsistent formatting detected. Run 'mise run fmt':"
    echo "$out"
    exit 1
fi
