#!/bin/sh
# Traces a conformance server container's network system calls from a sidecar.
#
#   egress-trace.sh start <server-container> <trace-prefix>   prints the trace container
#   egress-trace.sh stop <trace-container>
#
# The sidecar joins only the server container's process namespace
# (--pid container:<server>) with only CAP_SYS_PTRACE and no network, and
# runs Debian's strace on its PID 1, the conformance supervisor, following
# every process it starts: `strace -ff -e trace=network`, one file per
# process at <trace-prefix>.<pid> (assert-offline-egress-trace.sh reads them).
# Neither the caller nor its job container needs privileges, the host's
# process namespace or strace. Before tracing it proves that PID 1 there is
# the supervisor, so a runtime that ignored --pid container: would fail here
# rather than trace nothing and pass. stop waits for strace to end with its
# tracee (the server stopped) and removes the sidecar.
#
# The sidecar fails closed: if strace cannot attach, start fails and the
# conformance run with it. Should a hosted runner's kernel or Docker profile
# refuse the attach (EPERM), widen the sidecar alone, by the smallest
# --security-opt that admits ptrace there; never the job container. Nothing
# beyond CAP_SYS_PTRACE is added before that is seen.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$here/docker-host-path.sh"

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1
}

trace_dockerfile='FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f
RUN apt-get update && apt-get install -y --no-install-recommends strace \
    && rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["strace"]
'
trace_image=velvet-egress-trace:$(printf '%s' "$trace_dockerfile" | sha256 | cut -c1-16)

case "${1:-}" in
start)
	[ "$#" -eq 3 ] || { echo "usage: $0 start <server-container> <trace-prefix>" >&2; exit 2; }
	server=$2
	directory=$(dirname "$3")
	name=$(basename "$3")
	mkdir -p "$directory"
	directory=$(CDPATH= cd -- "$directory" && pwd)
	if ! docker image inspect "$trace_image" >/dev/null 2>&1; then
		# Through buildx and loaded into the engine: under a selected docker-container builder
		# (the release job's), a plain docker build leaves the image in the build cache.
		docker buildx version >/dev/null 2>&1 || {
			echo "egress trace: docker buildx is required (Debian: docker-buildx)" >&2
			exit 1
		}
		printf '%s' "$trace_dockerfile" | docker buildx build --load --quiet --tag "$trace_image" - >/dev/null
	fi
	supervisor=$(docker run --rm --pid "container:$server" --network none --entrypoint cat "$trace_image" /proc/1/cmdline |
		tr '\0' ' ')
	case "$supervisor" in
	*/conformance\ supervise*) ;;
	*)
		echo "egress trace: PID 1 beside $server is \"$supervisor\", not its conformance supervisor; the runtime did not share the server's process namespace" >&2
		exit 1
		;;
	esac
	trace=$server-egress-trace-$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')
	docker run --detach --name "$trace" --pid "container:$server" --cap-add SYS_PTRACE --network none \
		--mount type=bind,src="$(docker_host_path "$directory")",dst=/trace \
		"$trace_image" -ff -e trace=network -o "/trace/$name" -p 1 >/dev/null
	# As before the sidecar: give strace a second to attach, then require it running.
	sleep 1
	if [ "$(docker inspect --format '{{.State.Running}}' "$trace")" != true ]; then
		docker logs "$trace" >&2 || true
		docker rm --force "$trace" >/dev/null 2>&1 || true
		echo "egress trace: strace did not attach to $server" >&2
		exit 1
	fi
	printf '%s\n' "$trace"
	;;
stop)
	[ "$#" -eq 2 ] || { echo "usage: $0 stop <trace-container>" >&2; exit 2; }
	# strace may report a nonzero teardown status after a clean tracee exit; the
	# egress assertion validates the captured system calls themselves.
	docker wait "$2" >/dev/null 2>&1 || true
	docker rm --force "$2" >/dev/null 2>&1 || true
	;;
*)
	echo "usage: $0 start <server-container> <trace-prefix> | stop <trace-container>" >&2
	exit 2
	;;
esac
