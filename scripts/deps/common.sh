# Shared by scripts/deps/report.sh and scripts/deps/scan-images.sh (sourced, not run).
#
# Both run their tool in the image scripts/deps/Dockerfile builds, tagged by a hash of what goes
# into it, as `make check-container` does with its image. Their caches are named volumes with the
# check's owner labels, shared by every worktree; on Apple's container runtime each is a disk
# image capped at its size, and `scripts/dev/check-in-container.sh --clean-all` removes them with
# the check's own.

deps_hash() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum
	else
		shasum -a 256
	fi | cut -c1-16
}

deps_root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
deps_owner_label=app.velvet.dev-check
deps_tools_image=velvet-dev-check-tools:$(cat "$deps_root/scripts/deps/Dockerfile" \
	"$deps_root/scripts/deps/renovate/package.json" \
	"$deps_root/scripts/deps/renovate/package-lock.json" | deps_hash)

# deps_tools_image_build builds the tools image unless it is already loaded.
deps_tools_image_build() {
	if ! docker image inspect "$deps_tools_image" >/dev/null 2>&1; then
		docker buildx build --load --tag "$deps_tools_image" "$deps_root/scripts/deps"
	fi
}

# deps_ensure_volume <name> <size> creates a shared cache volume, capped where the runtime
# allows, and refuses one that exists with other labels.
deps_ensure_volume() {
	name=$1 size=$2
	if ! docker volume inspect "$name" >/dev/null 2>&1; then
		if [ "$(uname -s)" = Darwin ] && command -v container >/dev/null 2>&1 &&
			[ "$(docker version --format '{{.Server.Os}}')" = macOS ]; then
			container volume create -s "$size" --label "$deps_owner_label=1" \
				--label "$deps_owner_label.worktree=shared" "$name" >/dev/null
		else
			docker volume create --label "$deps_owner_label=1" \
				--label "$deps_owner_label.worktree=shared" "$name" >/dev/null
		fi
	fi
	labels=$(docker volume inspect --format \
		"{{index .Labels \"$deps_owner_label\"}} {{index .Labels \"$deps_owner_label.worktree\"}}" "$name")
	if [ "$labels" != "1 shared" ]; then
		echo "$name already exists with different ownership labels" >&2
		exit 1
	fi
}
