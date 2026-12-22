#!/usr/bin/env bash
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

if [[ ! "$GITHUB_REF_NAME" =~ ^v[0-9][0-9A-Za-z._+-]*$ ]]; then
  echo "Invalid release version" >&2
  exit 1
fi

commit=$(git rev-parse HEAD)
if [[ $(git rev-parse --verify "refs/tags/$GITHUB_REF_NAME^{commit}") != "$commit" ]]; then
  echo "Release tag does not point to the checked-out commit" >&2
  exit 1
fi
if ! git merge-base --is-ancestor "$commit" refs/remotes/origin/main; then
  echo "Release commit is not on main" >&2
  exit 1
fi

conclusion=$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs" \
  -f event=push -f branch=main -f head_sha="$commit" -F per_page=1 \
  --jq '.workflow_runs[0].conclusion // ""')
if [[ "$conclusion" != success ]]; then
  echo "Release commit must have a successful CI push run on main. Rerun this workflow after CI passes." >&2
  exit 1
fi

printf 'commit=%s\n' "$commit" >> "$GITHUB_OUTPUT"
