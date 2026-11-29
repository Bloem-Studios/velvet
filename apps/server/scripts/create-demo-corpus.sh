#!/bin/sh
set -eu
# Bind mounts name host paths, also when this runs in a CI job container.
. "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/docker-host-path.sh"

if [ "$#" -ne 2 ]; then
	echo "usage: create-demo-corpus.sh <velvet-server-image> <output-root>" >&2
	exit 2
fi

image=$1
output_root=$2
unset CDPATH
repository_root=$(cd -- "$(dirname "$0")/.." && pwd)
manifest="$repository_root/demo/corpus/manifest.json"
caption="$repository_root/demo/corpus/caption.en.vtt"
license="$repository_root/demo/corpus/LICENSE.md"
big_buck_bunny="$repository_root/demo/corpus/media/flat/Big_Buck_Bunny_720p_30s.mp4"

for command in docker jq stat; do
	command -v "$command" >/dev/null || {
		echo "demo corpus generation requires $command" >&2
		exit 1
	}
done
if command -v sha256sum >/dev/null; then
	sha256_file() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null; then
	sha256_file() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	echo "demo corpus generation requires sha256sum or shasum" >&2
	exit 1
fi
[ ! -e "$output_root" ] || {
	echo "demo corpus output already exists: $output_root" >&2
	exit 1
}

parent=$(dirname "$output_root")
mkdir -p "$parent"
temporary_root=$(mktemp -d "$parent/.velvet-demo-corpus.XXXXXX")
cleanup() {
	rm -rf "$temporary_root"
}
trap cleanup EXIT INT TERM
mkdir -p "$temporary_root/media/flat" "$temporary_root/media/vr"

docker run --rm --network=none --user "$(id -u):$(id -g)" \
	--mount type=bind,src="$(docker_host_path "$temporary_root/media")",dst=/corpus \
	--mount type=bind,src="$(docker_host_path "$caption")",dst=/input/caption.vtt,readonly \
	--entrypoint /opt/velvet-media/bin/ffmpeg "$image" \
	-hide_banner -loglevel error -cpuflags 0 -filter_threads 1 -filter_complex_threads 1 -fflags +bitexact \
	-f lavfi -i testsrc2=size=640x360:rate=24 \
	-f lavfi -i sine=frequency=440:sample_rate=48000 -i /input/caption.vtt -t 3 \
	-map 0:v:0 -map 1:a:0 -map 2:s:0 -c:v mpeg4 -q:v 5 -flags:v +bitexact -threads:v 1 \
	-c:a aac -b:a 96k -flags:a +bitexact -threads:a 1 -c:s mov_text -metadata:s:s:0 language=eng \
	-metadata creation_time=1970-01-01T00:00:00Z -map_metadata -1 -movflags +faststart \
	/corpus/flat/Velvet_Demo_Flat_Captioned.mp4

docker run --rm --network=none --user "$(id -u):$(id -g)" \
	--mount type=bind,src="$(docker_host_path "$temporary_root/media")",dst=/corpus \
	--entrypoint /opt/velvet-media/bin/ffmpeg "$image" \
	-hide_banner -loglevel error -cpuflags 0 -filter_threads 1 -filter_complex_threads 1 -fflags +bitexact \
	-f lavfi -i testsrc2=size=320x360:rate=24 \
	-f lavfi -i smptebars=size=320x360:rate=24 \
	-f lavfi -i sine=frequency=660:sample_rate=48000 \
	-filter_complex '[0:v:0][1:v:0]hstack=inputs=2[v]' -t 3 \
	-map '[v]' -map 2:a:0 -c:v mpeg4 -q:v 5 -flags:v +bitexact -threads:v 1 \
	-c:a aac -b:a 96k -flags:a +bitexact -threads:a 1 \
	-metadata creation_time=1970-01-01T00:00:00Z -map_metadata -1 -movflags +faststart \
	/corpus/vr/Velvet_Demo_VR180_SBS.mp4

cp "$manifest" "$temporary_root/manifest.json"
cp "$license" "$temporary_root/LICENSE.md"
cp "$big_buck_bunny" "$temporary_root/media/flat/Big_Buck_Bunny_720p_30s.mp4"
jq -e '.schemaVersion == "velvet-demo-corpus-v1" and (.assets | length > 0)' \
	"$temporary_root/manifest.json" >/dev/null
jq -r '.assets[] | [.sha256, ("media/" + .relativePath), (.bytes | tostring)] | @tsv' \
	"$temporary_root/manifest.json" | {
mismatched=0
while IFS="	" read -r expected_hash relative_path expected_bytes; do
	asset="$temporary_root/$relative_path"
	actual_hash=$(sha256_file "$asset")
	actual_bytes=$(stat -c '%s' "$asset" 2>/dev/null || stat -f '%z' "$asset")
	[ "$actual_hash" = "$expected_hash" ] && [ "$actual_bytes" = "$expected_bytes" ] || {
		echo "generated demo asset does not match its approved manifest: $relative_path" >&2
		echo "expected sha256=$expected_hash bytes=$expected_bytes" >&2
		echo "actual sha256=$actual_hash bytes=$actual_bytes" >&2
		mismatched=1
	}
done
# Report every mismatch before failing.
[ "$mismatched" = 0 ] || exit 1
}

chmod -R a-w "$temporary_root"
mv "$temporary_root" "$output_root"
trap - EXIT INT TERM
printf 'created verified demo corpus: %s\n' "$output_root"
