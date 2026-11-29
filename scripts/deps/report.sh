#!/bin/sh
# Writes a report of outdated dependencies and stale image digests (`make deps-report`).
#
#   scripts/deps/report.sh
#
# Renovate, pinned with its whole dependency tree (scripts/deps/renovate/package-lock.json),
# runs in the tools image on the local platform in lookup-only dry-run mode: it reads the
# checkout, mounted read-only, and asks the public registries for newer releases. It needs no
# token and is given none, and it opens no branch, pull request or issue: the local platform has
# no remote to write to. It covers Dockerfiles, Compose files, npm, Go modules, Gradle, GitHub
# Actions, and digest-pinned images named in scripts, workflow steps and the release gate's
# third-party image list (scripts/deps/third-party-images.txt).
#
# Output, under the gitignored .tmp/deps-report/: deps-report.md (the readable report),
# renovate-report.json (Renovate's own) and renovate.log. The run reports and never fails on
# what it finds; it fails only when Renovate could not produce a report.
set -eu

. "$(dirname -- "$0")/common.sh"
cd "$deps_root"

out=$deps_root/.tmp/deps-report
mkdir -p "$out"
rm -f "$out/deps-report.md" "$out/renovate-report.json" "$out/renovate.log"

deps_tools_image_build
cache=velvet-dev-check-renovate
deps_ensure_volume "$cache" "${VELVET_DEPS_RENOVATE_CACHE_SIZE:-4G}"
common_dir=$(git rev-parse --path-format=absolute --git-common-dir)

# Only the variables named here reach the container, so no token from this shell does.
docker run --rm --cpus "${VELVET_DEV_CPUS:-4}" --memory "${VELVET_DEPS_MEMORY:-4g}" \
	--workdir "$deps_root" \
	--mount "type=bind,src=$deps_root,dst=$deps_root,readonly" \
	--mount "type=bind,src=$common_dir,dst=$common_dir,readonly" \
	--mount "type=bind,src=$out,dst=/out" \
	--mount "type=volume,src=$cache,dst=/var/cache/velvet/renovate,volume-nocopy" \
	--env HOME=/tmp --env "VELVET_DEV_OWNER=$(id -u):$(id -g)" --env LOG_LEVEL=info \
	--env "RENOVATE_CONFIG_FILE=$deps_root/scripts/deps/renovate/config.json" \
	--env GIT_OPTIONAL_LOCKS=0 --env GIT_CONFIG_COUNT=1 \
	--env GIT_CONFIG_KEY_0=safe.directory --env "GIT_CONFIG_VALUE_0=$deps_root" \
	"$deps_tools_image" sh scripts/deps/renovate-in-container.sh

sed -n '1,/^## /p' "$out/deps-report.md" | sed '$d'
echo "deps-report: wrote .tmp/deps-report/deps-report.md"
