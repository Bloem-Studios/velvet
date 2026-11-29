#!/bin/sh
# Hardware smoke harness: runs every media operation's FFmpeg graph on
# every GPU this host's FFmpeg can use (NVIDIA, VAAPI, QSV, VideoToolbox,
# AMD AMF, ARM v4l2m2m) and in software, and reports per-backend timing. A
# hardware pHash must equal the software value. Run it on each real machine
# (an Intel host for VAAPI, a Mac for VideoToolbox, any NVIDIA or AMD host).
#
#   scripts/gpu-smoke.sh                       # synthetic 3840x1920 SBS clip
#   scripts/gpu-smoke.sh -input scene.mp4 -stereo
#   scripts/gpu-smoke.sh -devices nvidia:0 -json
#   FFMPEG=/opt/velvet-media/bin/ffmpeg FFPROBE=/opt/velvet-media/bin/ffprobe scripts/gpu-smoke.sh
set -eu

repository_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repository_root/apps/server"
set -- ${FFMPEG:+-ffmpeg "$FFMPEG"} ${FFPROBE:+-ffprobe "$FFPROBE"} "$@"
exec go run ./cmd/velvet-gpu-smoke "$@"
