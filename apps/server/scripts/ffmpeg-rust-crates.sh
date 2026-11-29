#!/bin/sh
# Lists the Rust crates statically linked into the packaged FFmpeg: BtbN's rav1e and
# librsvg recipes build with cargo, and every crate they link needs its own license notice. For
# each crate it prints one JSON line {parent, name, version, license, checksum}, where checksum is
# the SHA-256 of the .crate file as Cargo.lock pins it. scripts/vendor-ffmpeg-licenses.mjs vendors
# the crates' license files from those exact .crate files.
#
# Resolution matches the recipes at the lock's buildRecipe commit: rav1e is built by cargo-c with
# its default features and capi; librsvg's meson build runs cargo-c for librsvg-c with avif (and
# capi). Only normal dependencies count, without procedural macros (build scripts, dev-dependencies
# and macros run while compiling and are not linked), for both Linux targets. Runs in a digest-pinned Rust container; needs network for the crate index.
#
#   sh scripts/ffmpeg-rust-crates.sh > /tmp/crates.jsonl
set -eu

image=rust@sha256:628183ec0eb88ecc4f1f0c5299ab59565ba6ec732bc5bc52842f2720f32d34c2 # rust:1.92-slim-trixie
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fetch() { # repository commit directory
  git -C "$work" init -q "$3"
  git -C "$work/$3" fetch -q --depth 1 "$1" "$2"
  git -C "$work/$3" checkout -q FETCH_HEAD
}
fetch https://github.com/xiph/rav1e.git 31435de9d76fddd38f6dcc31d4014574cebb2092 rav1e
fetch https://github.com/GNOME/librsvg.git 0c074d0a25adefd65843067306f9bc1fb609f68f librsvg

scripts=$(cd "$(dirname "$0")" && pwd)
docker run --rm --volume "$work:/work" --volume "$scripts:/scripts:ro" --workdir /work "$image" sh -eu -c '
  # The rav1e recipe runs `cargo update cc` first; cc is a build tool, never linked.
  (cd rav1e && cargo update -q cc)
  sh /scripts/ffmpeg-rust-crates-resolve.sh rav1e rav1e --features capi
  sh /scripts/ffmpeg-rust-crates-resolve.sh librsvg librsvg -p librsvg-c --features avif,capi
'
