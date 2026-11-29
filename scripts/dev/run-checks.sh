#!/bin/sh
# Runs inside the development image with the worktree and cache volumes mounted.
set -eu
npm_cache=${npm_config_cache:?missing npm cache path}

set -- "$GOCACHE" "$GOMODCACHE" "$npm_cache" \
	node_modules apps/web/node_modules apps/server/sdk/typescript/node_modules

# Some runtimes reset a volume's top directory to root on every mount, so the
# container starts as root, hands the mounted directories to the worktree
# owner, then drops to that owner for the checks.
if [ "$(id -u)" = 0 ] && [ -n "${VELVET_DEV_OWNER:-}" ] && [ "$VELVET_DEV_OWNER" != 0:0 ]; then
	owner_uid=${VELVET_DEV_OWNER%%:*}
	for directory do
		chown "$VELVET_DEV_OWNER" "$directory"
		if [ -n "$(find "$directory" -mindepth 1 ! -uid "$owner_uid" -print -quit)" ]; then
			chown -R "$VELVET_DEV_OWNER" "$directory"
		fi
	done
	exec env -u VELVET_DEV_OWNER setpriv --reuid="$owner_uid" --regid="${VELVET_DEV_OWNER#*:}" \
		--clear-groups --inh-caps=-all --bounding-set=-all sh "$0"
fi

report_usage() {
	echo "check-container cache volume usage"
	du -sh "$@" || true
	if [ "$VELVET_DEV_CAPPED_VOLUMES" = 1 ]; then
		df -h "$@" || true
	fi
}
trap 'report_usage "$@"' EXIT

if [ "$VELVET_DEV_CAPPED_VOLUMES" = 1 ]; then
	used=$(df -P "$GOCACHE" | awk 'NR == 2 { sub(/%$/, "", $5); print $5 }')
	if [ "$used" -ge 80 ]; then
		echo "check-container: Go build cache is ${used}% full. Cleaning it before checks."
		go clean -cache
	fi
fi

npm --prefix apps/server/sdk/typescript ci
npm --prefix apps/web ci
make check
