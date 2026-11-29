#!/bin/sh
# Generates the synthetic, rights-cleared Stash parity fixtures.
#
# Every input is an FFmpeg lavfi test source (testsrc2, sine), so the fixtures
# contain no third-party media. Encoder output is not byte-stable across FFmpeg
# builds, so the committed fixture bytes are the source of truth and
# internal/stashparity/testdata/manifest.json records their SHA-256. Re-run this
# script only to add or replace a fixture, then regenerate the goldens with
# ./scripts/stash-parity/stash-goldens.sh.
#
# Usage: generate-fixtures.sh <output-dir>
set -eu

output=${1:?usage: generate-fixtures.sh <output-dir>}
ffmpeg=${FFMPEG:-ffmpeg}
mkdir -p "$output"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

run() { "$ffmpeg" -nostdin -hide_banner -v error -y "$@"; }
x264="-c:v libx264 -preset veryfast -crf 38 -pix_fmt yuv420p"

# Long GOP: a single keyframe for the whole 24 s clip, B-frames, and an AAC
# track, so every exact seek decodes hundreds of frames from the only keyframe.
run -f lavfi -i testsrc2=size=320x180:rate=30 -f lavfi -i sine=frequency=440:sample_rate=48000 -t 24 \
	$x264 -g 720 -keyint_min 720 -sc_threshold 0 -bf 3 -c:a aac -b:a 48k -movflags +faststart \
	"$output/long-gop-h264.mp4"

# Variable frame rate: irregular frame drops with VFR timestamps preserved.
run -f lavfi -i testsrc2=size=320x180:rate=60 -t 12 \
	-vf "select='not(mod(n\,7))+not(mod(n\,5))+gt(t\,9)'" -fps_mode vfr $x264 -g 60 \
	"$output/vfr-h264.mkv"

# Rotation metadata: a 90 degree display matrix on an unrotated stream.
run -f lavfi -i testsrc2=size=320x180:rate=30 -t 8 $x264 -g 60 "$work/rotation.mp4"
run -display_rotation:v:0 90 -i "$work/rotation.mp4" -c copy "$output/rotation-90-h264.mp4"

# HDR10: HEVC Main 10 with PQ transfer, BT.2020 primaries and mastering metadata.
run -f lavfi -i testsrc2=size=320x180:rate=30 -t 8 -c:v libx265 -preset fast -crf 34 -pix_fmt yuv420p10le \
	-color_primaries bt2020 -color_trc smpte2084 -colorspace bt2020nc -tag:v hvc1 \
	-x265-params "log-level=error:hdr10=1:repeat-headers=1:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400" \
	"$output/hdr10-hevc-main10.mp4"

# Odd dimensions: 317x177, whose 160 px wide frame has an odd height.
# testsrc2 renders only even sizes, 4:2:0 crops round to even, and libx264
# crops odd sizes, so this is a 4:4:4 crop stored as lossless FFV1.
run -f lavfi -i testsrc2=size=320x180:rate=10 -t 4 -vf format=yuv444p,crop=317:177:1:1 \
	-c:v ffv1 -pix_fmt yuv444p -g 10 "$output/odd-dimensions-ffv1.mkv"

# Odd scaled height with a still checkerboard: 317x177 scales to 160x89 with
# scale=160:-1 but 160x90 with Stash's scale=160:-2, and the sharp edges make
# that one row change the pHash. Every frame is identical, so only the scale
# can change it.
run -f lavfi -i nullsrc=s=317x177:r=10 -frames:v 40 \
	-vf "format=yuv444p,geq=lum='if(eq(mod(floor(X/9)+floor(Y/9)\,2)\,0)\,235\,16)':cb=128:cr=128" \
	-c:v ffv1 -pix_fmt yuv444p -g 10 "$output/odd-height-checker-ffv1.mkv"

# Frame boundary: 599 frames at 60 fps (format duration 9.983333 s, which
# Stash rounds to 9.98 s) alternating black and white, so a sample time a few
# milliseconds off lands on the opposite frame. The superseded recipe's
# millisecond duration and summed fractions sample other frames here.
run -f lavfi -i nullsrc=s=320x180:r=60 -frames:v 599 \
	-vf "geq=lum='if(mod(N\,2)\,235\,16)':cb=128:cr=128,format=yuv420p" $x264 -g 600 -bf 3 \
	"$output/frame-boundary-h264.mp4"

# Very short: 0.4 s, 12 frames, so the 25 samples land on repeated frames.
run -f lavfi -i testsrc2=size=320x180:rate=30 -t 0.4 $x264 -g 12 "$output/very-short-h264.mp4"

# Below the OSHash chunk size: a valid video smaller than 64 KiB.
run -f lavfi -i testsrc2=size=96x54:rate=15 -t 1 $x264 -g 15 "$output/tiny-below-chunk-h264.mp4"

# Eight bytes: OSHash requires more than 8 bytes, so this file must be rejected.
printf 'VELVET08' >"$output/eight-bytes.mp4"
