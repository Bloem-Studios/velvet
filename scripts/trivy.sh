#!/bin/sh
# Runs the pinned Trivy release binary, verified by its published SHA-256.
#
#   scripts/trivy.sh <trivy arguments...>
#
# CI runs this inside its digest-pinned Debian job containers (the owner
# rule: our checks run on Debian; Trivy's own image is Alpine). The binary is
# Trivy 0.69.3's Linux release, fetched once into the cache directory
# (VELVET_TRIVY_CACHE, default ~/.cache/velvet/trivy-0.69.3) and used only if
# its archive matches the release's checksums.txt. To scan a local image it
# talks to the Docker engine through its socket, as the image did. The
# vulnerability database is not pinned: Trivy fetches the current one each run,
# which is what a vulnerability scan is for.
set -eu

version=0.69.3
case "$(uname -m)" in
x86_64 | amd64)
	asset=trivy_${version}_Linux-64bit.tar.gz
	sha256=1816b632dfe529869c740c0913e36bd1629cb7688bd5634f4a858c1d57c88b75
	;;
aarch64 | arm64)
	asset=trivy_${version}_Linux-ARM64.tar.gz
	sha256=7e3924a974e912e57b4a99f65ece7931f8079584dae12eb7845024f97087bdfd
	;;
*)
	echo "trivy.sh: no pinned Trivy for $(uname -m)" >&2
	exit 1
	;;
esac
cache=${VELVET_TRIVY_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/velvet/trivy-$version}
if [ ! -x "$cache/trivy" ]; then
	mkdir -p "$cache"
	archive="$cache/$asset"
	curl -fsSL --retry 3 -o "$archive" \
		"https://github.com/aquasecurity/trivy/releases/download/v$version/$asset"
	actual=$(sha256sum "$archive" | cut -d' ' -f1)
	if [ "$actual" != "$sha256" ]; then
		rm -f "$archive"
		echo "trivy.sh: $asset has SHA-256 $actual, want $sha256" >&2
		exit 1
	fi
	tar -xzf "$archive" -C "$cache" trivy
	rm -f "$archive"
fi
exec "$cache/trivy" "$@"
