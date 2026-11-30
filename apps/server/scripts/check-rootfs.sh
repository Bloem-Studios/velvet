#!/bin/sh
# Checks the server image's root filesystem (Dockerfile stage runtime-check), as velvet-base checks
# its own: the server adds its binaries and license texts, so the whole image is checked again.
#
#   check-rootfs.sh <rootfs> <out>
#
# Runs in a Debian trixie stage holding the assembled image at <rootfs>. It runs the image's own
# dynamic linker in a chroot on every ELF file in it, through the linker cache the base ships, and
# fails on any library or symbol version it cannot find. It also fails if the image holds a shell,
# apt, dpkg or busybox, or a recorded package without its copyright notice or dpkg record. It writes
# the closure report to <out>/usr/share/velvet/runtime-closure.txt, which the image ships.
set -eu
export LC_ALL=C

[ "$#" -eq 2 ] || { echo "usage: $0 <rootfs> <out>" >&2; exit 2; }
rootfs=$1 out=$2
triplet=$(uname -m)-linux-gnu

is_elf() {
	[ -f "$1" ] && [ ! -L "$1" ] && [ "$(head -c 4 "$1" | od -An -tx1 | tr -d ' \n')" = 7f454c46 ]
}

failed=0
for forbidden in bin/sh usr/bin/sh bin/bash usr/bin/bash bin/dash usr/bin/dash usr/bin/busybox bin/busybox \
	usr/bin/apt usr/bin/apt-get usr/bin/dpkg usr/bin/dpkg-query usr/bin/env usr/bin/perl; do
	if [ -e "$rootfs/$forbidden" ] || [ -L "$rootfs/$forbidden" ]; then
		echo "$0: the image ships /$forbidden" >&2
		failed=1
	fi
done
[ -f "$rootfs/usr/share/velvet/runtime-packages.txt" ] ||
	{ echo "$0: the base records no runtime packages" >&2; exit 1; }
while IFS='=' read -r package version; do
	[ -n "$version" ] && [ -f "$rootfs/usr/share/doc/$package/copyright" ] &&
		[ -f "$rootfs/var/lib/dpkg/status.d/$package" ] || {
		echo "$0: $package is recorded without its version, copyright notice or dpkg record" >&2
		failed=1
	}
done <"$rootfs/usr/share/velvet/runtime-packages.txt"

[ -f "$rootfs/etc/ld.so.cache" ] || { echo "$0: the image has no linker cache" >&2; exit 1; }
loader=$(cd "$rootfs" && find "usr/lib/$triplet" -maxdepth 1 -name 'ld-linux-*.so.*' | sort | sed -n 1p)
[ -n "$loader" ] || { echo "$0: the image has no dynamic linker" >&2; exit 1; }
mkdir -p "$out/usr/share/velvet"
report=$out/usr/share/velvet/runtime-closure.txt
: >"$report"
checked=0
# Every ELF file in the image, through the image's own dynamic linker. (The list is written first:
# dash has no pipefail, so a find piped into the loop could fail unseen.)
find "$rootfs" -xdev -type f ! -path "$rootfs/proc/*" ! -path "$rootfs/sys/*" ! -path "$rootfs/dev/*" | sort >"$out/files"
while IFS= read -r file; do
	is_elf "$file" || continue
	path=${file#"$rootfs"}
	# A static program (FFmpeg links glibc, the Go binaries nothing) has no dynamic segment.
	if ! readelf --program-headers --wide "$file" | grep -q -E '^ +DYNAMIC '; then
		echo "static $path" >>"$report"
		continue
	fi
	[ "$path" != "/$loader" ] || continue
	status=0
	listing=$(chroot "$rootfs" "/$loader" --list "$path" 2>&1) || status=$?
	case "$status:$listing" in
	0:*"not found"* | 0:*"cannot open"* | 0:*"error while loading"* | [1-9]*)
		echo "$0: $path does not load in the image (exit $status):" >&2
		echo "$listing" >&2
		failed=1
		;;
	esac
	echo "dynamic $path" >>"$report"
	checked=$((checked + 1))
done <"$out/files"
rm "$out/files"
[ "$checked" -gt 0 ] || { echo "$0: no dynamic ELF file was checked" >&2; exit 1; }
for binary in velvet-server velvet-performer-identity velvet-scene-match-transfer; do
	grep -qx "static /$binary" "$report" || { echo "$0: /$binary is missing or not static" >&2; failed=1; }
done
[ "$failed" = 0 ] || exit 1
echo "check-rootfs: $checked dynamic ELF files load in the image"
