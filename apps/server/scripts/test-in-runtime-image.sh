#!/bin/sh
# `go test`, with each package's tests run inside the shipped runtime image.
#
#   test-in-runtime-image.sh <image> [-count N] [-run RE] [-v] [-json] [-timeout D] [packages]
#
# The image is the Dockerfile's runtime-base: the Debian, FFmpeg and libraries
# production runs. This script runs on the caller's side (CI's Debian job
# container): it builds every package's test binary there (static, for the
# image's architecture), then runs each binary directly as the image's
# entrypoint, from the package's directory (docker run --workdir), with
# nothing else inside the image: no shell, no cd, no pipe, no package. Output
# is captured, converted (-json, through go tool test2json) and printed here,
# so the image may lose its shell and coreutils (a distroless base) and this
# still works.
#
# The image has no shell, but many tests stand in for FFmpeg with a #!/bin/sh
# script. For the tests alone, a static busybox is mounted at /bin/sh and its
# applets in /tests-shell, last on PATH, so the image's own binaries (its nice
# and ionice among them) still come first: VELVET_TEST_IMAGE_BUSYBOX names one
# for the image's architecture (CI's Debian job container installs
# busybox-static), and without it one is built from Debian's busybox-static
# with docker buildx. Nothing is added to the image. A runtime that cannot
# bind-mount a single file (Apple's container, behind a macOS Docker API)
# instead gets the applets mounted over /bin, which is the image's /usr/bin,
# with the image's own /usr/bin copied in over them first (by busybox's cp, run
# as the container's command): VELVET_TEST_IMAGE_SHELL_MOUNT=file or directory
# picks one, and by default a Linux daemon gets file.
#
# The tests see the image's own environment: VELVET_FFMPEG_PATH and
# VELVET_FFPROBE_PATH name its FFmpeg, which is also first on PATH. The Go
# toolchain is mounted read-only for the tests that build with go
# (VELVET_TEST_IMAGE_GOROOT, default `go env GOROOT`; it is static, so it needs
# no libraries), with the module cache and a fresh build cache. The repository
# is mounted read-only at its own path. With VELVET_TEST_IMAGE_NETWORK set the
# containers join that network; the test PostgreSQL variables, CI and the
# variables named in VELVET_TEST_IMAGE_ENV pass through.
# VELVET_TEST_IMAGE_PARALLEL packages run at once (default 4), each in a
# container of VELVET_TEST_IMAGE_MEMORY (default 4g). Results are printed in
# package order once every package has finished.
set -eu
set -f # a -run pattern must not glob

if [ "$#" -lt 1 ]; then
	echo "usage: $0 <image> [-count N] [-run RE] [-v] [-json] [-timeout D] [packages]" >&2
	exit 2
fi
image=$1
shift
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository=$(CDPATH= cd -- "$here/../../.." && pwd)
. "$here/docker-host-path.sh"

# go test's flags, as the test binary spells them.
flags=
json=
verbose=
timeout=10m
packages=
while [ "$#" -gt 0 ]; do
	case "$1" in
	-count | -run | -timeout)
		[ "$#" -ge 2 ] || { echo "$0: $1 needs a value" >&2; exit 2; }
		flag=$1 value=$2
		shift 2
		set -- "$flag=$value" "$@"
		continue
		;;
	-count=* | -run=*) flags="$flags -test.${1#-}" ;;
	-timeout=*) timeout=${1#-timeout=} ;;
	-v) verbose=1 ;;
	-json) json=1 ;;
	-*)
		echo "$0: unsupported go test flag $1" >&2
		exit 2
		;;
	*) packages="$packages $1" ;;
	esac
	shift
done
[ -n "$packages" ] || packages=.
if [ -n "$json" ]; then
	flags="$flags -test.v=test2json"
elif [ -n "$verbose" ]; then
	flags="$flags -test.v"
fi
flags="$flags -test.timeout=$timeout"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# The image runs as an unprivileged user: it reads the binaries and writes
# the build cache of the tests that build with go.
chmod 0755 "$work"
mkdir -m 1777 "$work/go-build"
architecture=$(docker image inspect --format '{{.Architecture}}' "$image")
goroot=${VELVET_TEST_IMAGE_GOROOT:-$(go env GOROOT)}
modcache=$(go env GOMODCACHE)

tab=$(printf '\t')
# shellcheck disable=SC2086 # word lists
go list -f "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}$tab{{.Dir}}{{end}}" $packages >"$work/packages"
[ -s "$work/packages" ] || { echo "$0: no test files in$packages" >&2; exit 1; }
# shellcheck disable=SC2046
CGO_ENABLED=0 GOOS=linux GOARCH=$architecture go test -c -o "$work/" $(cut -f1 "$work/packages")

# The tests' shell: busybox and a link for each of its applets.
mkdir "$work/shell"
if [ -n "${VELVET_TEST_IMAGE_BUSYBOX:-}" ]; then
	cp "$VELVET_TEST_IMAGE_BUSYBOX" "$work/shell/busybox"
	for applet in $("$work/shell/busybox" --list); do
		[ "$applet" = busybox ] || ln -s busybox "$work/shell/$applet"
	done
else
	docker buildx build --quiet --platform "linux/$architecture" --output "type=local,dest=$work/shell" - >/dev/null <<'EOF_SHELL'
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS busybox
RUN apt-get update && apt-get install -y --no-install-recommends busybox-static && \
    mkdir /out && cp "$(command -v busybox)" /out/busybox && \
    for applet in $(/out/busybox --list); do [ "$applet" = busybox ] || ln -s busybox "/out/$applet"; done
FROM scratch
COPY --from=busybox /out/ /
EOF_SHELL
fi
[ -x "$work/shell/busybox" ] || { echo "$0: no busybox for the tests' shell" >&2; exit 1; }
shell_mount=${VELVET_TEST_IMAGE_SHELL_MOUNT:-}
if [ -z "$shell_mount" ]; then
	case "$(docker version --format '{{.Server.Os}}')" in
	linux) shell_mount=file ;;
	*) shell_mount=directory ;;
	esac
fi

# The paths the Docker daemon sees, when this runs in a job container.
repository_physical=$(CDPATH= cd -- "$repository" && pwd -P)
repository_source=$(docker_host_path "$repository_physical")
work_source=$(docker_host_path "$work")
goroot_source=$(docker_host_path "$goroot")
modcache_source=$(docker_host_path "$modcache")
shell_source=$(docker_host_path "$work/shell")
case "$shell_mount" in
file)
	shell_mounts="type=bind,src=$shell_source,dst=/tests-shell,readonly type=bind,src=$shell_source/busybox,dst=/bin/sh,readonly"
	;;
directory)
	# The image's own /usr/bin replaces the applets of the same name.
	mkdir -m 0777 "$work/image-bin"
	docker run --rm --network none --user "$(id -u):$(id -g)" \
		--mount type=bind,src="$shell_source",dst=/tests-shell,readonly \
		--mount type=bind,src="$(docker_host_path "$work/image-bin")",dst=/image-bin \
		--entrypoint /tests-shell/busybox "$image" cp -r /usr/bin/. /image-bin/
	# (set -f is on: no glob.)
	for binary in $(ls "$work/image-bin"); do
		rm -f "$work/shell/$binary"
		cp -p "$work/image-bin/$binary" "$work/shell/"
	done
	[ -n "$(ls "$work/image-bin")" ] || { echo "$0: the image's /usr/bin was not copied for the tests" >&2; exit 1; }
	shell_mounts="type=bind,src=$shell_source,dst=/tests-shell,readonly type=bind,src=$shell_source,dst=/bin,readonly"
	;;
*)
	echo "$0: VELVET_TEST_IMAGE_SHELL_MOUNT must be file or directory" >&2
	exit 2
	;;
esac

run_package() {
	index=$1 package=$2 directory=$3
	set -- --rm --memory "${VELVET_TEST_IMAGE_MEMORY:-4g}" \
		--mount type=bind,src="$repository_source",dst="$repository_physical",readonly \
		--mount type=bind,src="$work_source",dst=/tests,readonly \
		--mount type=bind,src="$work_source/go-build",dst=/tests-go-build \
		--mount type=bind,src="$goroot_source",dst=/tests-go,readonly \
		--mount type=bind,src="$modcache_source",dst=/tests-go-mod,readonly \
		--env PATH=/opt/velvet-media/bin:/tests-go/bin:/usr/local/bin:/usr/bin:/bin:/tests-shell \
		--env HOME=/tmp --env GOCACHE=/tests-go-build --env GOMODCACHE=/tests-go-mod \
		--env GOFLAGS=-buildvcs=false --env GOTOOLCHAIN=local --env CGO_ENABLED=0 \
		--env VELVET_TEST_POSTGRES_ADMIN_DSN --env VELVET_TEST_POSTGRES_DSN --env VELVET_TEST_POSTGRES_MAJOR \
		--env CI --workdir "$directory" --entrypoint "/tests/$(basename "$package").test"
	for mount in $shell_mounts; do
		set -- "$@" --mount "$mount"
	done
	# The repository's path through a symlink (macOS's /tmp), as go list may
	# report it, names the same mount.
	if [ "$repository" != "$repository_physical" ]; then
		set -- "$@" --mount type=bind,src="$repository_source",dst="$repository",readonly
	fi
	for name in ${VELVET_TEST_IMAGE_ENV:-}; do
		set -- "$@" --env "$name"
	done
	if [ -n "${VELVET_TEST_IMAGE_NETWORK:-}" ]; then
		set -- "$@" --network "$VELVET_TEST_IMAGE_NETWORK"
	fi
	start=$(date +%s)
	status=0
	# shellcheck disable=SC2086 # flags is a word list
	docker run "$@" "$image" $flags >"$work/$index.out" 2>&1 </dev/null || status=$?
	echo "$status $(($(date +%s) - start))" >"$work/$index.result"
}

finished() { find "$work" -maxdepth 1 -name '*.result' | wc -l | tr -d ' '; }
parallel=${VELVET_TEST_IMAGE_PARALLEL:-4}
index=0
while IFS="$tab" read -r package directory; do
	index=$((index + 1))
	printf '%s\t%s\n' "$index" "$package" >>"$work/order"
	run_package "$index" "$package" "$directory" &
	while [ "$((index - $(finished)))" -ge "$parallel" ]; do
		sleep 1
	done
done <"$work/packages"
wait

failed=0
while IFS="$tab" read -r index package; do
	read -r status seconds <"$work/$index.result"
	[ "$status" = 0 ] || failed=1
	if [ -n "$json" ]; then
		go tool test2json -t -p "$package" <"$work/$index.out" || true
	elif [ "$status" = 0 ]; then
		[ -z "$verbose" ] || cat "$work/$index.out"
		printf 'ok  \t%s\t%ss\n' "$package" "$seconds"
	else
		cat "$work/$index.out"
		printf 'FAIL\t%s\t%ss\n' "$package" "$seconds"
	fi
done <"$work/order"
exit "$failed"
