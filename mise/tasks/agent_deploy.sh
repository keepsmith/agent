#!/usr/bin/env bash
#MISE description="Deploy the agent to public S3 bucket"
#MISE depends=["agent_build"]
#USAGE flag "-v --version <version>" default="latest" help="Agent version string"
#USAGE flag "-b --bucket <bucket>" default="stackforger-downloads-development" help="AWS bucket to upload the agent to"
#MISE alias="da"

set -euo pipefail

# shellcheck disable=SC2154 # usage_bucket and usage_version are injected by mise from #USAGE flags
aws s3 cp tmp/stackforger-agent "s3://${usage_bucket}/agent/stackforger-agent-linux-amd64-${usage_version}"
