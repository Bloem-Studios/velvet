#!/bin/sh
# Reads one image out of a BuildKit OCI archive (docker/build-push-action's type=oci output), offline,
# for the release publish job: what it reads is the archive the release gate scanned.
#
#   oci-archive.sh platform <archive>        prints the image's os/architecture[/variant]
#   oci-archive.sh label <archive> <key>     prints one label of the image's config (empty if unset)
#   oci-archive.sh sbom <archive>            prints the image's SPDX SBOM attestation (the predicate)
#
# The archive's index.json names one image index, which holds one image manifest and its
# attestation manifest (vnd.docker.reference.type=attestation-manifest). Anything else (no index,
# two images, no SPDX attestation) exits 1: the release ships one image per architecture, each with
# its SBOM. Needs tar and jq.
set -eu

usage() {
	echo "usage: $0 platform <archive> | label <archive> <key> | sbom <archive>" >&2
	exit 2
}

[ "$#" -ge 2 ] || usage
command=$1 archive=$2
case "$command" in
platform | sbom) [ "$#" -eq 2 ] || usage ;;
label) [ "$#" -eq 3 ] || usage ;;
*) usage ;;
esac
[ -f "$archive" ] || { echo "$0: no archive $archive" >&2; exit 1; }

fail() {
	echo "$0: $archive: $*" >&2
	exit 1
}

# blob <sha256:...> prints that blob's bytes.
blob() {
	case "$1" in
	sha256:*) tar -xOf "$archive" "blobs/sha256/${1#sha256:}" ;;
	*) fail "unsupported digest $1" ;;
	esac
}

top=$(tar -xOf "$archive" index.json | jq -r '
	if (.manifests | length) == 1 then .manifests[0] | "\(.mediaType) \(.digest)" else "many" end')
case "$top" in
"application/vnd.oci.image.index.v1+json "*) index=${top#* } ;;
*) fail "index.json does not name exactly one image index ($top)" ;;
esac
image=$(blob "$index" | jq -r '
	[.manifests[] | select(.annotations["vnd.docker.reference.type"] != "attestation-manifest")] |
	if length == 1 then .[0] | "\(.digest) \(.platform.os)/\(.platform.architecture)\(if .platform.variant then "/" + .platform.variant else "" end)"
	else "many" end')
[ "$image" != many ] || fail "the image index does not hold exactly one image"
digest=${image% *}

case "$command" in
platform) printf '%s\n' "${image#* }" ;;
label)
	config=$(blob "$digest" | jq -r .config.digest)
	blob "$config" | jq -r --arg key "$3" '.config.Labels[$key] // ""'
	;;
sbom)
	attestation=$(blob "$index" | jq -r --arg digest "$digest" '
		[.manifests[] | select(.annotations["vnd.docker.reference.type"] == "attestation-manifest" and
			.annotations["vnd.docker.reference.digest"] == $digest)] |
		if length == 1 then .[0].digest else "none" end')
	[ "$attestation" != none ] || fail "no attestation manifest for $digest"
	layer=$(blob "$attestation" | jq -r '
		[.layers[] | select(.annotations["in-toto.io/predicate-type"] == "https://spdx.dev/Document")] |
		if length == 1 then .[0].digest else "none" end')
	[ "$layer" != none ] || fail "no single SPDX attestation for $digest"
	blob "$layer" | jq '.predicate'
	;;
esac
