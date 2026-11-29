#!/bin/sh
# Hardware smoke test of a Velvet server image's media stack, for an operator
# to run on a host with a GPU render node.
#
#   scripts/media/hw-smoke.sh [options] <image> <hevc-8bit-file> <hevc-10bit-file>
#
# Options:
#   --device <path>      render node to pass in (default /dev/dri/renderD128)
#   --render-gid <gid>   group that owns it (default: the node's group)
#   --driver <name>      set LIBVA_DRIVER_NAME (default: none, libva picks the
#                        node's own driver: iHD on Intel, radeonsi on AMD)
#   --timeout <seconds>  per-run limit, after which the run is a FAIL and its
#                        container is removed (default 120)
#   --seconds <seconds>  how much of each file to decode, key-frame runs
#                        included (default 20)
#
# Every check is a throwaway container of <image> whose entrypoint is the
# image's own FFmpeg (/opt/velvet-media/bin/ffmpeg): one render node, the render
# group through --group-add, the two files mounted read-only, no network, a
# read-only root and no capabilities. The image has no shell and this script
# never needs one in it. The checks:
#   hwaccels           -hwaccels lists vaapi (and qsv on amd64);
#   vaapi-init         -init_hw_device vaapi opens the node; its libva and
#                      driver lines are printed, as vainfo would;
#   vaapi-hevc8/10     a VAAPI decode of each file, its frames downloaded from
#                      the GPU (so a silent fall back to software fails);
#   qsv-hevc8/10       the same through QSV (hevc_qsv on a QSV device derived
#                      from VAAPI); skipped when the image has no qsv hwaccel;
#   vaapi-keyframes8/10  a key-frame-only (-skip_frame nokey) VAAPI decode,
#                      as Velvet's sprite and preview passes run.
# A run passes only if FFmpeg exits 0, reports through -progress that it
# finished (progress=end) and output at least one frame. Every run has -xerror:
# FFmpeg conceals a broken frame and carries on by default, and a driver that
# returns corrupt or failed decodes without hanging is one of the failures this
# test is for, so a decode error fails the run instead.
# Each prints PASS, FAIL or SKIP on its own line; the logs stay in a temporary
# directory the script names at the end. It exits 1 if any check failed.
set -eu

docker=${DOCKER:-docker}
device=/dev/dri/renderD128
render_gid=
driver=
limit=120
seconds=20

usage() {
	sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//' >&2
	exit 2
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--device) device=$2; shift 2 ;;
	--render-gid) render_gid=$2; shift 2 ;;
	--driver) driver=$2; shift 2 ;;
	--timeout) limit=$2; shift 2 ;;
	--seconds) seconds=$2; shift 2 ;;
	-h | --help) usage ;;
	--) shift; break ;;
	-*) usage ;;
	*) break ;;
	esac
done
[ "$#" -eq 3 ] || usage
image=$1

absolute() {
	case "$1" in
	/*) printf '%s\n' "$1" ;;
	*) printf '%s/%s\n' "$(pwd)" "$1" ;;
	esac
}
hevc8=$(absolute "$2")
hevc10=$(absolute "$3")
for file in "$hevc8" "$hevc10"; do
	[ -f "$file" ] && [ -r "$file" ] || { echo "$0: cannot read $file" >&2; exit 2; }
	case "$file" in *,*) echo "$0: a media path may not contain a comma: $file" >&2; exit 2 ;; esac
done
[ -c "$device" ] || { echo "$0: $device is not a character device" >&2; exit 2; }
if [ -z "$render_gid" ]; then
	render_gid=$(stat -c %g "$device" 2>/dev/null || stat -f %g "$device")
fi
case "$render_gid" in '' | *[!0-9]*) echo "$0: render group id '$render_gid' is not a number" >&2; exit 2 ;; esac
case "$limit$seconds" in *[!0-9]*) echo "$0: --timeout and --seconds take whole seconds" >&2; exit 2 ;; esac

logs=$(mktemp -d "${TMPDIR:-/tmp}/velvet-hw-smoke.XXXXXX")
failed=0
run=0

# ffmpeg <log> <ffmpeg arguments...>: one throwaway container, killed after
# the limit. Returns FFmpeg's exit status (124 on timeout).
ffmpeg() {
	log=$1
	shift
	run=$((run + 1))
	name=velvet-hw-smoke-$$-$run
	set -- --rm --name "$name" \
		--network none --read-only --cap-drop ALL --security-opt no-new-privileges \
		--device "$device" --group-add "$render_gid" \
		--mount "type=bind,src=$hevc8,dst=/media/hevc-8bit,readonly" \
		--mount "type=bind,src=$hevc10,dst=/media/hevc-10bit,readonly" \
		--entrypoint /opt/velvet-media/bin/ffmpeg \
		${driver:+--env "LIBVA_DRIVER_NAME=$driver"} \
		"$image" -hide_banner -nostdin "$@"
	"$docker" run "$@" >"$log" 2>&1 &
	pid=$!
	waited=0
	while kill -0 "$pid" 2>/dev/null; do
		if [ "$waited" -ge "$limit" ]; then
			"$docker" rm -f "$name" >/dev/null 2>&1 || true
			kill "$pid" 2>/dev/null || true
			wait "$pid" 2>/dev/null || true
			echo "timed out after ${limit}s" >>"$log"
			return 124
		fi
		sleep 1
		waited=$((waited + 1))
	done
	status=0
	wait "$pid" || status=$?
	return "$status"
}

report() {
	result=$1 check=$2 detail=${3:-}
	printf '%-5s %s%s\n' "$result" "$check" "${detail:+ ($detail)}"
	[ "$result" != FAIL ] || failed=1
}

# check <name> <ffmpeg arguments...>: one run with -xerror, its progress
# report (frame=<n> ... progress=end) in its log.
check() {
	check_name=$1
	shift
	log=$logs/$check_name.log
	status=0
	ffmpeg "$log" -xerror -nostats -progress pipe:1 "$@" || status=$?
	frames=$(sed -n 's/^frame=\([0-9][0-9]*\)$/\1/p' "$log" | sed -n '$p')
	if [ "$status" -eq 124 ]; then
		report FAIL "$check_name" "timed out after ${limit}s; check the host's kernel log for a GPU hang"
	elif [ "$status" -ne 0 ]; then
		report FAIL "$check_name" "exit $status, $log"
	elif ! grep -qx 'progress=end' "$log"; then
		report FAIL "$check_name" "FFmpeg did not report the end of its run, $log"
	elif [ "${frames:-0}" -eq 0 ]; then
		report FAIL "$check_name" "no frame decoded, $log"
	else
		report PASS "$check_name" "$frames frames"
	fi
}

echo "image:        $image"
echo "render node:  $device (group $render_gid)"
# The Intel stack the image records, read without running anything in it.
container=$("$docker" create "$image" 2>/dev/null) && {
	"$docker" cp "$container:/usr/share/velvet/intel-media-stack.lock.json" - 2>/dev/null |
		tar -xOf - 2>/dev/null | sed -n 's/^ *"release": "\(.*\)",$/intel stack:  \1/p' || true
	"$docker" rm "$container" >/dev/null 2>&1 || true
}

status=0
ffmpeg "$logs/hwaccels.log" -hwaccels || status=$?
if [ "$status" -eq 0 ] && grep -qx vaapi "$logs/hwaccels.log"; then
	report PASS hwaccels "$(sed -n '2,$p' "$logs/hwaccels.log" | tr '\n' ' ' | sed 's/ $//')"
else
	report FAIL hwaccels "exit $status, $logs/hwaccels.log"
fi
qsv=0
grep -qx qsv "$logs/hwaccels.log" 2>/dev/null && qsv=1

vaapi="-init_hw_device vaapi=va:$device"
# shellcheck disable=SC2086 # word lists
check vaapi-init -v verbose $vaapi -f lavfi -i nullsrc=s=64x64:d=0.04 -frames:v 1 -f null -
grep -E 'libva info|VAAPI driver|Initialised VAAPI' "$logs/vaapi-init.log" 2>/dev/null | sed 's/^/      /' || true
version=$(sed -n 's/.*VAAPI driver: \(.*\)\.$/\1/p' "$logs/vaapi-init.log" 2>/dev/null | sed -n 1p)
echo "VA driver:    ${version:-unknown}"

decode="-hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi"
# shellcheck disable=SC2086
check vaapi-hevc8 $vaapi $decode -t "$seconds" -i /media/hevc-8bit -vf hwdownload,format=nv12 -f null -
# shellcheck disable=SC2086
check vaapi-hevc10 $vaapi $decode -t "$seconds" -i /media/hevc-10bit -vf hwdownload,format=p010le -f null -

if [ "$qsv" = 1 ]; then
	qsvdecode="$vaapi -init_hw_device qsv=qs@va -hwaccel qsv -hwaccel_device qs -hwaccel_output_format qsv -c:v hevc_qsv"
	# shellcheck disable=SC2086
	check qsv-hevc8 $qsvdecode -t "$seconds" -i /media/hevc-8bit -vf hwdownload,format=nv12 -f null -
	# shellcheck disable=SC2086
	check qsv-hevc10 $qsvdecode -t "$seconds" -i /media/hevc-10bit -vf hwdownload,format=p010le -f null -
else
	report SKIP qsv-hevc8 "the image has no qsv hwaccel"
	report SKIP qsv-hevc10 "the image has no qsv hwaccel"
fi

# shellcheck disable=SC2086
check vaapi-keyframes8 $vaapi -skip_frame nokey $decode -t "$seconds" -i /media/hevc-8bit -vf hwdownload,format=nv12 -f null -
# shellcheck disable=SC2086
check vaapi-keyframes10 $vaapi -skip_frame nokey $decode -t "$seconds" -i /media/hevc-10bit -vf hwdownload,format=p010le -f null -

echo "logs:         $logs"
exit "$failed"
