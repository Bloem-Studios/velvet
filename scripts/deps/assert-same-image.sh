#!/bin/sh
# Fails unless an image the Docker engine holds is the single-platform image in an OCI archive.
#
#   scripts/deps/assert-same-image.sh <oci-archive> <image-reference>
#
# The release-container workflow exports each image to the OCI archive it scans
# (scripts/deps/scan-images.sh --archives) and uploads, with its SBOM and provenance, then loads
# the same build (every step a cache hit, SOURCE_DATE_EPOCH fixing the timestamps) into the
# engine for the conformance proofs, the offline bundle and the direct-install archive; the
# engine cannot load an image index with attestations. This proves the loaded image is the
# archive's before anything trusts the scan for it: their image configs must be the same bytes
# (same digest), and so their layers, diff ID for diff ID. Needs tar, jq and sha256sum.
set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: $0 <oci-archive> <image-reference>" >&2
	exit 2
fi
archive=$1 image=$2

blob() { tar -xOf "$archive" "blobs/sha256/${1#sha256:}"; }

# index.json names one entry: the image's manifest or, with attestations, an index holding it.
top=$(tar -xOf "$archive" index.json | jq -er 'if (.manifests | length) == 1 then .manifests[0] else error("index.json names \(.manifests | length) entries, want one") end')
top_digest=$(printf '%s' "$top" | jq -er .digest)
index_digest=
case "$(printf '%s' "$top" | jq -er .mediaType)" in
application/vnd.oci.image.index.v1+json)
	index_digest=$top_digest
	# Attestation manifests carry an unknown/unknown platform; the image is the one entry left.
	manifest_digest=$(blob "$top_digest" | jq -er '[.manifests[] | select(.annotations["vnd.docker.reference.type"] != "attestation-manifest")] |
		if length == 1 then .[0].digest else error("the index holds \(length) image manifests, want one") end')
	;;
application/vnd.oci.image.manifest.v1+json) manifest_digest=$top_digest ;;
*)
	echo "assert-same-image: $archive: index.json names neither an OCI manifest nor an index" >&2
	exit 1
	;;
esac
config_digest=$(blob "$manifest_digest" | jq -er .config.digest)
archive_layers=$(blob "$config_digest" | jq -ec .rootfs.diff_ids)

engine_id=$(docker image inspect --format '{{.Id}}' "$image")
engine_layers=$(docker image inspect --format '{{json .RootFS.Layers}}' "$image" | jq -ec .)
echo "assert-same-image: $archive: index ${index_digest:-none}, manifest $manifest_digest, config $config_digest"
echo "assert-same-image: $image: ID $engine_id"

# The engine's image ID is its config digest with the classic image store; with the containerd
# store it is a manifest or index digest, which need not be the archive's, so the config is read
# from `docker image save` instead.
engine_config=$engine_id
if [ "$engine_id" != "$config_digest" ]; then
	saved=$(mktemp -d "${TMPDIR:-/tmp}/velvet-same-image.XXXXXX")
	trap 'rm -rf "$saved"' EXIT
	docker image save -o "$saved/image.tar" "$image"
	config_path=$(tar -xOf "$saved/image.tar" manifest.json | jq -er 'if length == 1 then .[0].Config else error("the saved archive holds \(length) images") end')
	engine_config=sha256:$(tar -xOf "$saved/image.tar" "$config_path" | sha256sum | cut -d' ' -f1)
	echo "assert-same-image: $image: config $engine_config (from docker image save)"
fi
if [ "$engine_config" != "$config_digest" ]; then
	echo "assert-same-image: FAILED: $image is not the image in $archive (config $engine_config, want $config_digest)" >&2
	exit 1
fi
if [ "$engine_layers" != "$archive_layers" ]; then
	echo "assert-same-image: FAILED: $image's layers are not $archive's" >&2
	echo "  engine:  $engine_layers" >&2
	echo "  archive: $archive_layers" >&2
	exit 1
fi
echo "assert-same-image: ok: $image is the image in $archive, config $config_digest"
