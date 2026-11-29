#!/bin/sh
# Runs inside the tools image for `make deps-report` (scripts/deps/report.sh): the checkout is
# mounted read-only, /out is the report directory, and Renovate's cache is a shared volume.
set -eu
cache=/var/cache/velvet/renovate

# Some runtimes reset a volume's top directory to root on every mount, so the container starts
# as root, hands the cache to the worktree owner, then drops to that owner (as the development
# check does), and the report it writes belongs to that owner.
if [ "$(id -u)" = 0 ] && [ -n "${VELVET_DEV_OWNER:-}" ] && [ "$VELVET_DEV_OWNER" != 0:0 ]; then
	owner_uid=${VELVET_DEV_OWNER%%:*}
	chown "$VELVET_DEV_OWNER" "$cache"
	if [ -n "$(find "$cache" -mindepth 1 ! -uid "$owner_uid" -print -quit)" ]; then
		chown -R "$VELVET_DEV_OWNER" "$cache"
	fi
	exec env -u VELVET_DEV_OWNER setpriv --reuid="$owner_uid" --regid="${VELVET_DEV_OWNER#*:}" \
		--clear-groups --inh-caps=-all --bounding-set=-all sh "$0"
fi

# The command line outranks the configuration file and the environment: whatever else is set,
# this run is on the local platform and only looks dependencies up.
status=0
renovate --platform=local --dry-run=lookup --report-type=file --report-path=/out/renovate-report.json \
	>/out/renovate.log 2>&1 || status=$?
if [ ! -s /out/renovate-report.json ]; then
	tail -n 40 /out/renovate.log >&2
	echo "deps-report: Renovate wrote no report (exit $status); its log is .tmp/deps-report/renovate.log" >&2
	exit 1
fi
# Renovate exits non-zero when any lookup failed; the report lists those, so it still stands.
node scripts/deps/renovate-report.mjs /out/renovate-report.json /out/renovate.log >/out/deps-report.md
