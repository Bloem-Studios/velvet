#!/bin/sh
set -eu

hash() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum
	else
		shasum -a 256
	fi | cut -c1-16
}

usage() {
	echo "usage: $0 [--clean [worktree-path] | --clean-all]" >&2
	exit 2
}

root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
cd "$root"
prefix=velvet-dev-check
owner_label=app.velvet.dev-check
worktree_label=$owner_label.worktree

if [ "${1:-}" = --clean ] && [ "$#" -eq 2 ]; then
	# Resolve a removed worktree by its parent and original directory name.
	parent=$(CDPATH='' cd -- "$(dirname -- "$2")" && pwd -P)
	worktree=$(printf '%s' "$parent/$(basename -- "$2")" | hash)
else
	worktree=$(printf '%s' "$root" | hash)
fi

volume_labels() {
	docker volume inspect --format "{{index .Labels \"$owner_label\"}} {{index .Labels \"$worktree_label\"}}" "$1"
}

case "${1:-}" in
--clean|--clean-all)
	[ "$#" -le 2 ] || usage
	[ "$1" = --clean ] || [ "$#" -eq 1 ] || usage
	volumes=$(docker volume ls --quiet --filter "label=$owner_label=1")
	result=0
	for volume in $volumes; do
		case "$volume" in
		"$prefix"-*)
			labels=$(volume_labels "$volume") || continue
			case "$1:$labels" in
			"--clean:1 $worktree"|--clean-all:1\ *) docker volume rm "$volume" || result=1 ;;
			esac
		;;
		esac
	done
	exit "$result"
	;;
'') [ "$#" -eq 0 ] || usage ;;
*) usage ;;
esac

server_os=$(docker version --format '{{.Server.Os}}')
capped=0
work_uid=$(id -u)
work_gid=$(id -g)
if [ "$(uname -s)" = Darwin ] && [ "$server_os" = macOS ] && command -v container >/dev/null 2>&1; then
	capped=1
fi

ensure_volume() {
	volume=$1 size=$2 scope=$3
	# Never adopt a volume with a coincidentally matching name.
	if ! docker volume inspect "$volume" >/dev/null 2>&1; then
		set -- --label "$owner_label=1" --label "$worktree_label=$scope"
		if [ "$capped" = 1 ]; then
			container volume create -s "$size" "$@" "$volume" >/dev/null
		else
			docker volume create "$@" "$volume" >/dev/null
		fi
	fi
	labels=$(volume_labels "$volume")
	if [ "$labels" != "1 $scope" ]; then
		echo "check-container: $volume already exists with different ownership labels" >&2
		exit 1
	fi
}

bake_file=scripts/dev/docker-bake.hcl
image=$prefix:$(cat scripts/dev/Dockerfile "$bake_file" apps/server/Dockerfile | hash)
if ! docker image inspect "$image" >/dev/null 2>&1; then
	VELVET_DEV_IMAGE=$image docker buildx bake --file "$bake_file" --load check
fi

go_build=$prefix-go-build
go_mod=$prefix-go-mod
npm_cache=$prefix-npm
modules_root=$prefix-$worktree-modules-root
modules_web=$prefix-$worktree-modules-web
modules_sdk=$prefix-$worktree-modules-sdk

ensure_volume "$go_build" "${VELVET_DEV_GO_BUILD_SIZE:-30G}" shared
ensure_volume "$go_mod" "${VELVET_DEV_GO_MOD_SIZE:-10G}" shared
ensure_volume "$npm_cache" "${VELVET_DEV_NPM_SIZE:-5G}" shared
ensure_volume "$modules_root" "${VELVET_DEV_NODE_MODULES_SIZE:-5G}" "$worktree"
ensure_volume "$modules_web" "${VELVET_DEV_NODE_MODULES_SIZE:-5G}" "$worktree"
ensure_volume "$modules_sdk" "${VELVET_DEV_NODE_MODULES_SIZE:-5G}" "$worktree"

common_dir=$(git rev-parse --path-format=absolute --git-common-dir)
postgres=$root/apps/server/scripts/test-postgres.sh
network=$prefix-$worktree-$$
postgres_name=$network-postgres
runner=
network_created=
postgres_started=

# The shared cache volumes are attached to one container at a time (a runtime that gives each
# container its own VM attaches a volume's disk image to only one of them), so one check runs at
# a time on this machine: a second waits here instead of failing to start.
lock_dir=${TMPDIR:-/tmp}/velvet-dev-check.lock
lock_held=

release_lock() {
	if [ -n "$lock_held" ]; then
		rm -rf "$lock_dir"
		lock_held=
	fi
}

acquire_lock() {
	announced=
	until mkdir "$lock_dir" 2>/dev/null; do
		holder=$(cat "$lock_dir/pid" 2>/dev/null || true)
		if [ -n "$holder" ] && ! kill -0 "$holder" 2>/dev/null; then
			# The run that held it is gone: its lock is stale.
			rm -rf "$lock_dir"
			continue
		fi
		if [ -z "$announced" ]; then
			echo "check-container: another check is running; waiting for it to finish."
			announced=1
		fi
		sleep 10
	done
	echo $$ > "$lock_dir/pid"
	lock_held=1
}

cleanup_services() {
	if [ -n "$runner" ]; then
		if docker rm --force --volumes "$runner" >/dev/null; then
			runner=
		fi
	fi
	if [ -n "$postgres_started" ]; then
		if "$postgres" stop "$postgres_name"; then
			postgres_started=
		else
			echo "check-container: could not remove test PostgreSQL" >&2
		fi
	fi
	if [ -n "$network_created" ]; then
		if docker network rm "$network" >/dev/null; then
			network_created=
		fi
	fi
	release_lock
}

trap cleanup_services EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

acquire_lock

set -- --workdir "$root" \
	--mount "type=bind,src=$root,dst=$root" \
	--mount "type=volume,src=$go_build,dst=/var/cache/velvet/go-build,volume-nocopy" \
	--mount "type=volume,src=$go_mod,dst=/var/cache/velvet/go-mod,volume-nocopy" \
	--mount "type=volume,src=$npm_cache,dst=/var/cache/velvet/npm,volume-nocopy" \
	--mount "type=volume,src=$modules_root,dst=$root/node_modules,volume-nocopy" \
	--mount "type=volume,src=$modules_web,dst=$root/apps/web/node_modules,volume-nocopy" \
	--mount "type=volume,src=$modules_sdk,dst=$root/apps/server/sdk/typescript/node_modules,volume-nocopy" \
	--env GOCACHE=/var/cache/velvet/go-build --env GOMODCACHE=/var/cache/velvet/go-mod \
	--env npm_config_cache=/var/cache/velvet/npm


docker network create "$network" >/dev/null
network_created=1
postgres_started=1
postgres_env=$(VELVET_TEST_POSTGRES_NETWORK=$network "$postgres" start "$postgres_name")

# Docker receives the DSNs as literal environment entries from the helper.
while IFS= read -r entry; do
	case "$entry" in
	VELVET_TEST_POSTGRES_ADMIN_DSN=*|VELVET_TEST_POSTGRES_DSN=*|VELVET_TEST_POSTGRES_MAJOR=*)
		set -- "$@" --env "$entry"
		;;
	esac
done <<EOF_POSTGRES
$postgres_env
EOF_POSTGRES

# Honor file mode checks even when the Docker client runs as root.
if [ "$work_uid" = 0 ]; then
	set -- "$@" --cap-drop DAC_OVERRIDE --cap-drop DAC_READ_SEARCH
fi

runner=$(docker create --name "$prefix-$worktree-$$" --network "$network" \
	--cpus "${VELVET_DEV_CPUS:-8}" --memory "${VELVET_DEV_MEMORY:-24g}" \
	--env "VELVET_DEV_OWNER=$work_uid:$work_gid" \
	--mount "type=bind,src=$common_dir,dst=$common_dir,readonly" \
	--env HOME=/tmp --env "VELVET_DEV_CAPPED_VOLUMES=$capped" --env CYPRESS_INSTALL_BINARY=0 \
	--env GIT_OPTIONAL_LOCKS=0 --env GIT_CONFIG_COUNT=1 \
	--env GIT_CONFIG_KEY_0=safe.directory --env "GIT_CONFIG_VALUE_0=$root" \
	--env VELVET_WORKFLOW_LINT_DIRECT=1 \
	--env VELVET_SKIP_NATIVE_SDK_CHECK=1 --env "GOFLAGS=${GOFLAGS:--p=4}" \
	--env VELVET_TEST_DEADLINE_SCALE \
	"$@" "$image" sh scripts/dev/run-checks.sh)

run_checks() {
	docker start "$runner" >/dev/null
	docker logs --follow "$runner"
	check_exit=$(docker wait "$runner")
	return "$check_exit"
}

run_checks &
check_pid=$!
status=0
wait "$check_pid" || status=$?
cleanup_services
[ "$status" -eq 0 ] || exit "$status"

if command -v swift >/dev/null 2>&1 && swift --version >/dev/null 2>&1 &&
	command -v java >/dev/null 2>&1 && java -version >/dev/null 2>&1 &&
	command -v node >/dev/null 2>&1; then
	./apps/server/scripts/check-native-sdk-generation.sh
else
	echo "check-container: skipped host native SDK fixtures (Swift, Java and Node are required)."
fi
