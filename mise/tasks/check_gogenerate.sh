#!/usr/bin/env bash
#MISE description="Check if go generate is up-to-date"

set -euo pipefail

mise run generate
STATUS=$(git status --porcelain)
if [ -n "$STATUS" ]; then
    git status --porcelain
    echo "Run \`mise run generate\` and commit the changes."
    exit 1
fi

exit 0
