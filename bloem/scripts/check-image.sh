#!/bin/sh
# Usage: check-image.sh server <image> <full-commit>
# Exits 0 when every check passes; otherwise prints the failing check and exits 1.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck disable=SC1091
. "$here/../upstream-release.env"

fail() { echo "FAIL: $*" >&2; exit 1; }

label() { docker image inspect --format "{{ index .Config.Labels \"$2\" }}" "$1"; }

# Asserts a label on the image has the expected value.
check_label() {
  got=$(label "$image" "$1")
  [ "$got" = "$2" ] || fail "label $1 is '$got', expected '$2'"
}

# The images have no shell, so look for a path with docker create + docker cp.
check_path() {
  cid=$(docker create "$image" version)
  if docker cp "$cid:$1" - >/dev/null 2>&1; then rc=0; else rc=1; fi
  docker rm "$cid" >/dev/null
  [ "$rc" -eq 0 ] || fail "$1 is missing from $image"
}

check_labels() {
  check_label org.opencontainers.image.revision "$commit"
  check_label org.bloem-studios.upstream-release "$UPSTREAM_TAG"
}

check_server() {
  check_labels
  out=$(docker run --rm "$image" version) || fail "'$image version' did not run"
  want_version="$UPSTREAM_TAG+bloem.$(printf %s "$commit" | cut -c1-12)"
  got_version=$(printf %s "$out" | sed -n 's/.*"version" *: *"\([^"]*\)".*/\1/p')
  got_commit=$(printf %s "$out" | sed -n 's/.*"commit" *: *"\([^"]*\)".*/\1/p')
  [ "$got_version" = "$want_version" ] || fail "reported version is '$got_version', expected '$want_version'"
  [ "$got_commit" = "$commit" ] || fail "reported commit is '$got_commit', expected '$commit'"
  check_path /usr/share/velvet/plugins/index.json
  check_path /opt/velvet-media/bin/ffmpeg
}

[ $# -eq 3 ] || { echo "usage: $0 server <image> <full-commit>" >&2; exit 2; }
mode=$1 image=$2 commit=$3
case "$mode" in
  server) check_server ;;
  *) echo "unknown mode '$mode' (expected: server)" >&2; exit 2 ;;
esac
echo "PASS: $mode checks on $image"
