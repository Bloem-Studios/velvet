#!/bin/sh
# ffmpeg and ffprobe commands that run the shipped runtime image's own.
#
#   runtime-image-media-tools.sh start <image> <directory>
#   runtime-image-media-tools.sh stop <directory>
#
# For a process outside the image that needs FFmpeg (the TypeScript SDK's
# end-to-end run builds media with ffmpeg and starts a server that probes it):
# start writes <directory>/ffmpeg and <directory>/ffprobe, for
# VELVET_FFMPEG_PATH and VELVET_FFPROBE_PATH, and starts one container of
# <image> for them; stop removes it. Each call is a `docker exec` of
# /opt/velvet-media/bin/<tool> in that container, with the image's libraries
# (a container start per call would cost a second each). Nothing is copied out
# of the image and nothing runs in it but its own FFmpeg: the container idles
# on an FFmpeg reading a 1 fps null source, so it works on a base with no
# shell. The repository and TMPDIR are mounted at their own paths, so path
# arguments under them mean the same inside; calls run as the caller's user,
# so they write where the caller can.
set -eu

usage() {
	echo "usage: $0 start <image> <directory> | stop <directory>" >&2
	exit 2
}
[ "$#" -ge 1 ] || usage
command=$1
shift
case "$command" in
start)
	[ "$#" -eq 2 ] || usage
	image=$1
	directory=$2
	here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
	repository=$(CDPATH= cd -- "$here/../../.." && pwd)
	temporary=$(CDPATH= cd -- "${TMPDIR:-/tmp}" && pwd)
	. "$here/docker-host-path.sh"
	mkdir -p "$directory"
	container=velvet-media-tools-$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')
	# Each directory is mounted at its path and, when a symlink leads to it
	# (macOS's /tmp), at its physical path too: a caller may pass either.
	set --
	paths=
	for path in "$repository" "$temporary"; do
		physical=$(CDPATH= cd -- "$path" && pwd -P)
		for alias in "$path" "$physical"; do
			case " $paths " in *" $alias "*) continue ;; esac
			paths="$paths $alias"
			set -- "$@" --mount type=bind,src="$(docker_host_path "$physical")",dst="$alias"
		done
	done
	docker run --detach --name "$container" --network none --no-healthcheck \
		--user "$(id -u):$(id -g)" --memory "${VELVET_MEDIA_TOOLS_MEMORY:-4g}" "$@" \
		--entrypoint /opt/velvet-media/bin/ffmpeg "$image" \
		-hide_banner -loglevel error -re -f lavfi -i nullsrc=s=16x16:r=1 -f null - >/dev/null
	echo "$container" >"$directory/container"
	for tool in ffmpeg ffprobe; do
		cat >"$directory/$tool" <<EOF
#!/bin/sh
# The runtime image's $tool (scripts/runtime-image-media-tools.sh).
workdir=/
for mounted in$paths; do
	case "\$PWD" in "\$mounted" | "\$mounted"/*) workdir=\$PWD ;; esac
done
exec docker exec --interactive --workdir "\$workdir" --user "\$(id -u):\$(id -g)" "$container" /opt/velvet-media/bin/$tool "\$@"
EOF
		chmod 0755 "$directory/$tool"
	done
	"$directory/ffmpeg" -hide_banner -version | sed -n 1p
	;;
stop)
	[ "$#" -eq 1 ] || usage
	[ -f "$1/container" ] || exit 0
	docker rm --force "$(cat "$1/container")" >/dev/null 2>&1 || true
	rm -f "$1/container"
	;;
*) usage ;;
esac
