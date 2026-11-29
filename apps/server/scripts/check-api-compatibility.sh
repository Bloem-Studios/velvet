#!/bin/sh
set -eu

repository_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
baseline_tag=${API_BASELINE_TAG:-api-v0.3.0}
# Breaking changes accepted on purpose against this baseline; each line
# silences exactly one oasdiff error. See the file's header and docs/sdk.md.
acknowledged="$repository_root/api/acknowledged-breaking-changes.txt"
baseline=$(mktemp)
trap 'rm -f "$baseline"' EXIT

# A baseline is a committed copy under api/baselines/ (the public repository starts after the
# baseline tags were cut), or else the contract at that Git tag.
if [ -f "$repository_root/api/baselines/$baseline_tag.yaml" ]; then
  cp "$repository_root/api/baselines/$baseline_tag.yaml" "$baseline"
else
  git -C "$repository_root" show "$baseline_tag:apps/server/api/openapi.yaml" >"$baseline"
fi
go run github.com/oasdiff/oasdiff@v1.37.0 breaking \
  "$baseline" "$repository_root/api/openapi.yaml" --fail-on ERR --err-ignore "$acknowledged"
