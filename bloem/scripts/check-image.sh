#!/bin/sh
# Usage: check-image.sh server|web <image> <full-commit>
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

# Reads a file out of the image with docker create + docker cp (no shell in the image).
read_path() {
  cid=$(docker create "$image" version)
  if out=$(docker cp "$cid:$1" - 2>/dev/null | tar -xOf - 2>/dev/null); then rc=0; else rc=1; fi
  docker rm "$cid" >/dev/null
  [ "$rc" -eq 0 ] || fail "$1 is missing from $image"
  printf '%s\n' "$out"
}

check_web() {
  check_labels
  guard=/app/src/server/cross-site-request-guard.js
  read_path "$guard" | grep -F "origin === 'null' && req.headers['sec-fetch-site'] === 'same-origin'" >/dev/null \
    || fail "$guard lacks the sign-out (null Origin) fix"
  check_path /app/dist/index.html
  # The build stamps package.json with a build-time date version, so the version
  # field cannot be compared. The runtime dependency block is what node_modules must match.
  deps='/^  "dependencies": {/,/^  }/p'
  got_deps=$(read_path /app/package.json | sed -n "$deps")
  want_deps=$(git -C "$here" show "$UPSTREAM_TAG:apps/web/package.json" | sed -n "$deps")
  [ -n "$want_deps" ] || fail "cannot read the dependencies of apps/web/package.json at $UPSTREAM_TAG"
  [ "$got_deps" = "$want_deps" ] || fail "package.json dependencies differ from $UPSTREAM_TAG, so node_modules would not match"
  over='/^  "overrides": {/,/^  }/p'
  got_over=$(read_path /app/package.json | sed -n "$over")
  want_over=$(git -C "$here" show "$UPSTREAM_TAG:apps/web/package.json" | sed -n "$over")
  [ -n "$want_over" ] || fail "cannot read the overrides of apps/web/package.json at $UPSTREAM_TAG"
  [ "$got_over" = "$want_over" ] || fail "package.json overrides differ from $UPSTREAM_TAG, so node_modules would not match"
}

[ $# -eq 3 ] || { echo "usage: $0 server|web <image> <full-commit>" >&2; exit 2; }
mode=$1 image=$2 commit=$3
case "$mode" in
  server) check_server ;;
  web) check_web ;;
  *) echo "unknown mode '$mode' (expected: server, web)" >&2; exit 2 ;;
esac
echo "PASS: $mode checks on $image"
