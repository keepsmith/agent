#!/usr/bin/env bash
#MISE description="Check formatting of .go files, exit non-zero if any are unformatted"
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

mise run fmt
STATUS=$(git status --porcelain)
if [ -n "$STATUS" ]; then
    git status --porcelain
    echo "Run \`mise run fmt\` and commit the changes."
    exit 1
fi

exit 0
