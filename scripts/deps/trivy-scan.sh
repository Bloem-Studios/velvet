#!/bin/sh
# The vulnerability scan itself, run only by scripts/deps/scan-images.sh once it has checked the
# exception files: in the tools image locally, or in place in CI's Debian job container
# (VELVET_SCAN_DIRECT=1).
#
#   scripts/deps/trivy-scan.sh images <server-image> <web-image>
#   scripts/deps/trivy-scan.sh archives <server-archive> <web-archive>
#   scripts/deps/trivy-scan.sh rootfs <directory>
#   scripts/deps/trivy-scan.sh third-party
#
# images names references the Docker engine holds; archives, OCI layout or `docker image save`
# tarballs (the release workflow scans the very OCI archives it uploads). Both also scan the apps'
# lockfiles and the third-party images. rootfs scans an unpacked tree with the server's
# exceptions: the direct-install archive before it is packed. third-party scans only the
# third-party images: each pinned reference in scripts/deps/third-party-images.txt, read from its
# registry by digest for VELVET_SCAN_PLATFORM (default linux/amd64), with that image's own
# exceptions (scripts/deps/trivyignore/<repository>.yaml). The images and archives modes also scan
# the SBOM of the Intel media stack velvet-base builds from source, as the amd64 server image ships
# it (/usr/share/velvet/intel-media-stack.cdx.json), when VELVET_SCAN_INTEL_SBOM names a copy:
# those libraries are neither Debian packages nor language artifacts, so the image scan cannot see
# them. scan-images.sh copies it out of an image it scans; the release workflow passes it. rootfs
# scans the copy the tree ships, and only if it ships one. Exit status: 0 when nothing fixable of HIGH
# or CRITICAL severity was found, 1 when something was, 2 when the list is missing, empty or
# malformed (scripts/deps/third-party-list.sh), 3 when Trivy could not run (say the network is
# down): a scan that did not run never passes.
set -eu

if [ "${VELVET_SCAN_EXCEPTIONS_CHECKED:-}" != 1 ]; then
	echo "trivy-scan: run scripts/deps/scan-images.sh, which checks the exception files first" >&2
	exit 2
fi

root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
cd "$root"
mode=${1:-}
case "$mode:$#" in
images:3 | archives:3 | rootfs:2 | third-party:1) shift ;;
*)
	echo "usage: $0 images|archives <server> <web> | rootfs <directory> | third-party" >&2
	exit 2
	;;
esac
db_cache=${VELVET_TRIVY_DB_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/trivy}
trivy() { sh scripts/trivy.sh "$@"; }
platform=${VELVET_SCAN_PLATFORM:-linux/amd64}
# The list, refused (exit 2) before Trivy runs unless every line is one digest-pinned reference
# with its own exceptions file.
. scripts/deps/third-party-list.sh
third_party_read

if ! trivy --version >/dev/null; then
	echo "scan-images: DID NOT RUN: could not fetch the pinned Trivy release (is the network up?)." >&2
	exit 3
fi
echo "== Vulnerability database"
if ! trivy image --cache-dir "$db_cache" --download-db-only --skip-version-check --no-progress; then
	echo "scan-images: DID NOT RUN: could not download Trivy's vulnerability database (is the network up?)." >&2
	echo "scan-images: nothing was scanned, so nothing passed." >&2
	exit 3
fi

# Only fixable HIGH and CRITICAL findings fail; Trivy exits 2 for them, so any other non-zero
# exit is Trivy failing to scan.
gate() {
	trivy "$@" --cache-dir "$db_cache" --skip-db-update --skip-version-check --no-progress --scanners vuln \
		--ignore-unfixed --severity HIGH,CRITICAL --exit-code 2 --format table --table-mode detailed
}
found=
broken=
scan() {
	label=$1
	shift
	echo "== $label"
	result=0
	gate "$@" || result=$?
	case "$result" in
	0) echo "ok: $label has no fixable HIGH or CRITICAL vulnerability" ;;
	2) found="$found
  - $label" ;;
	*) broken="$broken
  - $label (Trivy exit $result)" ;;
	esac
}

# image_input <archive> <name> sets input to what Trivy reads for an archive: a `docker image
# save` tarball as it is, an OCI layout tarball (buildx's OCI export) unpacked into a private
# directory, since Trivy reads an OCI layout only as a directory. Either way the bytes are the
# archive's. (Not called in a command substitution: its directory must outlive the call.)
unpacked=
image_input() {
	input=$1
	if tar -tf "$1" manifest.json >/dev/null 2>&1; then
		return
	fi
	if [ -z "$unpacked" ]; then
		unpacked=$(mktemp -d "${TMPDIR:-/tmp}/velvet-trivy-oci.XXXXXX")
		trap 'rm -rf "$unpacked"' EXIT
	fi
	mkdir "$unpacked/$2"
	tar -xf "$1" -C "$unpacked/$2"
	input=$unpacked/$2
}

sbom=${VELVET_SCAN_INTEL_SBOM:-}
if [ -n "$sbom" ] && [ ! -f "$sbom" ]; then
	echo "trivy-scan: VELVET_SCAN_INTEL_SBOM names $sbom, which does not exist" >&2
	exit 2
fi
case "$mode" in
images)
	scan "server image ($1)" image --ignorefile apps/server/.trivyignore.yaml "$1"
	scan "Web image ($2)" image --ignorefile apps/web/.trivyignore.yaml "$2"
	;;
archives)
	image_input "$1" server
	scan "server image ($1)" image --ignorefile apps/server/.trivyignore.yaml --input "$input"
	image_input "$2" web
	scan "Web image ($2)" image --ignorefile apps/web/.trivyignore.yaml --input "$input"
	;;
rootfs)
	scan "unpacked tree ($1)" rootfs --ignorefile apps/server/.trivyignore.yaml "$1"
	sbom=$1/usr/share/velvet/intel-media-stack.cdx.json
	[ -f "$sbom" ] || sbom=
	;;
third-party)
	# Only the third-party images: the SBOM is the server image's.
	sbom=
	;;
esac
# The same gate and exceptions as the server image, on the components the SBOM names.
if [ -n "$sbom" ]; then
	scan "Intel media stack SBOM ($sbom)" sbom --ignorefile apps/server/.trivyignore.yaml "$sbom"
fi
if [ "$mode" != rootfs ]; then
	# What the releases ship beside our images (Postgres, Valkey, the data-init helper), exactly as
	# pinned: the index digest, from its registry, for the platform the release is for, each with
	# its own exceptions only. Trivy's standard input is not the list this loop reads.
	while IFS= read -r image; do
		[ -n "$image" ] || continue
		scan "third-party image $image ($platform)" image --ignorefile "$(third_party_exceptions "$image")" \
			--image-src remote --platform "$platform" "$image" </dev/null
	done <<EOF
$third_party_images
EOF
fi
if [ "$mode" = images ] || [ "$mode" = archives ]; then
	# The lockfiles, production dependencies only (Trivy leaves npm devDependencies out): what the
	# images are built from, caught before an image is.
	scan "Server lockfiles (go.mod, the TypeScript SDK)" fs --ignorefile apps/server/.trivyignore.yaml \
		--skip-dirs '**/node_modules' --skip-dirs '**/bundled-plugins' apps/server
	scan "Web lockfile" fs --ignorefile apps/web/.trivyignore.yaml --skip-dirs '**/node_modules' apps/web
fi

if [ -n "$broken" ]; then
	echo "scan-images: DID NOT RUN for:$broken" >&2
	echo "scan-images: those targets were not scanned, so the gate does not pass." >&2
	exit 3
fi
if [ -n "$found" ]; then
	echo "scan-images: FAILED: fixable HIGH or CRITICAL vulnerabilities in:$found" >&2
	echo "scan-images: update the package or base image (make deps-report lists stale digests)." >&2
	echo "scan-images: a third-party image moves to the newest patch release of its major version, pinned" >&2
	echo "scan-images: by digest in scripts/deps/third-party-images.txt and every file that references it." >&2
	echo "scan-images: an exception goes in that app's .trivyignore.yaml (a third-party image's in its" >&2
	echo "scan-images: own scripts/deps/trivyignore/<repository>.yaml), with a reason and an expiry." >&2
	exit 1
fi
echo "scan-images: passed: no fixable HIGH or CRITICAL vulnerabilities"
