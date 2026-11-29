#!/bin/sh
# The release vulnerability gate (`make scan-images`; docs/ci.md): fails on any fixable HIGH or
# CRITICAL vulnerability in the server and Web images, in the apps' lockfiles, or in the
# third-party images the releases ship (scripts/deps/third-party-images.txt: Postgres, Valkey,
# the data-init helper).
#
#   scripts/deps/scan-images.sh [<server-image> <web-image>]
#   scripts/deps/scan-images.sh --archives <server-archive> <web-archive>
#   scripts/deps/scan-images.sh --rootfs <directory>
#   scripts/deps/scan-images.sh --third-party
#
# By default it scans the images deploy/compose/build-local-images.sh tags for HEAD
# (velvet-server:local-<commit> and velvet-web:local-<commit>), and that script runs it after every
# build, before it writes the release pins. --archives scans OCI layout or `docker image save`
# tarballs: the release-container workflow scans the OCI archives it then uploads. --rootfs scans
# an unpacked tree with the server's exceptions: the workflow's direct-install archive, before it
# is packed. The image and archive runs also scan each third-party image as pinned, by digest from
# its registry, for VELVET_SCAN_PLATFORM (default linux/amd64: the platform the release is built
# for); --third-party scans only those, say after bumping a pin. The Intel media stack's SBOM is
# scanned from the server image's own copy: copied out of an image it scans, or named by
# VELVET_SCAN_INTEL_SBOM (the release workflow's archives).
#
# First it reads the third-party list (scripts/deps/third-party-list.sh) and stops with exit 2
# when it is missing, lists nothing, or has a line that is not exactly one name:tag@sha256:<64
# hex> reference with its own exceptions file. Then it checks the exception files
# (apps/server/.trivyignore.yaml, apps/web/.trivyignore.yaml and each listed image's
# scripts/deps/trivyignore/<repository>.yaml; scripts/deps/check-trivy-ignores.sh): an expired,
# open-ended, unexplained, wildcard or malformed entry fails the gate before Trivy reads the file.
#
# Trivy is scripts/trivy.sh's pinned, checksum-verified release. Locally it runs in the tools
# image (scripts/deps/Dockerfile), reading each image from an archive (`docker image save` for an
# image reference); Trivy and its vulnerability database are cached in the shared volume
# velvet-dev-check-trivy, which on the Mac's Apple container runtime is a disk image capped at
# 4 GB (VELVET_TRIVY_CACHE_SIZE). The database is fetched when it is stale: when it cannot be,
# the gate says so and fails (exit 3), never passes. With VELVET_SCAN_DIRECT=1 (CI's Debian job
# containers) it runs in place.
set -eu

. "$(dirname -- "$0")/common.sh"
cd "$deps_root"

mode=images
case "${1:-}:$#" in
:0)
	commit=$(git rev-parse --short=12 HEAD)
	set -- "velvet-server:local-$commit" "velvet-web:local-$commit"
	;;
--archives:3) mode=archives && shift ;;
--rootfs:2) mode=rootfs && shift ;;
--third-party:1) mode=third-party && shift ;;
-*) mode=usage ;;
*:2) ;;
*) mode=usage ;;
esac
if [ "$mode" = usage ]; then
	echo "usage: $0 [<server-image> <web-image>] | --archives <server-archive> <web-archive> | --rootfs <directory> | --third-party" >&2
	exit 2
fi

# Every mode reads the list, so a malformed one fails before anything is scanned or built.
. scripts/deps/third-party-list.sh
third_party_read

case "$mode" in
images)
	for image do
		if ! docker image inspect "$image" >/dev/null 2>&1; then
			echo "scan-images: no image $image; build it first (deploy/compose/build-local-images.sh) or name the images to scan" >&2
			exit 2
		fi
	done
	;;
archives)
	for archive do
		if [ ! -f "$archive" ]; then
			echo "scan-images: no archive $archive" >&2
			exit 2
		fi
	done
	;;
rootfs)
	if [ ! -d "$1" ]; then
		echo "scan-images: no directory $1" >&2
		exit 2
	fi
	;;
esac

echo "== Trivy exceptions"
# shellcheck disable=SC2046 # repository paths, one a line, none with spaces (check-trivy-ignores.sh refuses them).
if ! sh scripts/deps/check-trivy-ignores.sh apps/server/.trivyignore.yaml apps/web/.trivyignore.yaml \
	$(third_party_exception_files); then
	echo "scan-images: FAILED: an exception above has expired or is not one the gate accepts." >&2
	exit 1
fi
export VELVET_SCAN_EXCEPTIONS_CHECKED=1

if [ "${VELVET_SCAN_DIRECT:-}" = 1 ]; then
	exec sh scripts/deps/trivy-scan.sh "$mode" "$@"
fi

deps_tools_image_build
cache=velvet-dev-check-trivy
deps_ensure_volume "$cache" "${VELVET_TRIVY_CACHE_SIZE:-4G}"

sbom='' third=''
absolute() { (CDPATH='' cd -- "$(dirname -- "$1")" && printf '%s/%s\n' "$(pwd -P)" "$(basename -- "$1")"); }
# What the tools container scans, mounted read-only under /scan: an image as an archive.
case "$mode" in
images)
	archives=$(mktemp -d "${TMPDIR:-/tmp}/velvet-scan-images.XXXXXX")
	trap 'rm -rf "$archives"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	echo "scan-images: exporting $1 and $2"
	docker image save -o "$archives/server.tar" "$1"
	docker image save -o "$archives/web.tar" "$2"
	# The amd64 server image's Intel stack SBOM (none on arm64).
	container=$(docker create "$1")
	if docker cp "$container:/usr/share/velvet/intel-media-stack.cdx.json" "$archives/intel-media-stack.cdx.json" >/dev/null 2>&1; then
		sbom=/scan/intel-media-stack.cdx.json
	fi
	docker rm "$container" >/dev/null
	first="type=bind,src=$archives,dst=/scan,readonly" second=
	set -- archives /scan/server.tar /scan/web.tar
	;;
archives)
	# Directories, not single files: not every container runtime binds a file.
	server=$(absolute "$1") web=$(absolute "$2")
	first="type=bind,src=$(dirname -- "$server"),dst=/scan/server,readonly"
	second="type=bind,src=$(dirname -- "$web"),dst=/scan/web,readonly"
	set -- archives "/scan/server/$(basename -- "$server")" "/scan/web/$(basename -- "$web")"
	if [ -n "${VELVET_SCAN_INTEL_SBOM:-}" ]; then
		given=$(absolute "$VELVET_SCAN_INTEL_SBOM")
		third="type=bind,src=$(dirname -- "$given"),dst=/scan/sbom,readonly"
		sbom=/scan/sbom/$(basename -- "$given")
	fi
	;;
rootfs)
	first="type=bind,src=$(CDPATH='' cd -- "$1" && pwd -P),dst=/scan/rootfs,readonly" second=
	set -- rootfs /scan/rootfs
	;;
third-party)
	# Read from their registries: nothing to mount.
	first='' second=''
	set -- third-party
	;;
esac

status=0
docker run --rm --cpus "${VELVET_DEV_CPUS:-4}" --memory "${VELVET_SCAN_MEMORY:-4g}" \
	--workdir "$deps_root" \
	--mount "type=bind,src=$deps_root,dst=$deps_root,readonly" \
	${first:+--mount "$first"} ${second:+--mount "$second"} ${third:+--mount "$third"} \
	--mount "type=volume,src=$cache,dst=/var/cache/velvet/trivy,volume-nocopy" \
	--env HOME=/tmp --env XDG_CACHE_HOME=/var/cache/velvet/trivy --env VELVET_SCAN_EXCEPTIONS_CHECKED=1 \
	--env "VELVET_SCAN_PLATFORM=${VELVET_SCAN_PLATFORM:-linux/amd64}" --env "VELVET_SCAN_INTEL_SBOM=$sbom" \
	"$deps_tools_image" sh scripts/deps/trivy-scan.sh "$@" || status=$?
exit "$status"
