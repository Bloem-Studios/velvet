#!/bin/sh
# Builds and checks the server image's root filesystem on a distroless base
# (Dockerfile stages runtime-libraries and runtime-check).
#
#   runtime-rootfs.sh collect <base-status.d> <out>
#   runtime-rootfs.sh check <rootfs> <out>
#
# collect runs in a Debian trixie stage of the image's architecture. It
# installs the GPU runtimes FFmpeg opens when a device is present, then copies
# into <out> each Debian package those runtimes need that the distroless base
# (whose package records are <base-status.d>) does not already ship: the
# packages apt installed with them, and every package owning a library in
# their shared-library closure. The runtimes built from source
# (scripts/build-intel-media.sh) are already in the stage under
# /opt/velvet-media; their ELF files' Debian closure is collected the same way,
# and they are copied into the image by the Dockerfile, not here. A package is copied whole, less its
# documentation, so data files no ELF header names (libdrm's amdgpu.ids,
# Mesa's drirc.d) come along. With each it writes the package's copyright
# notice under /usr/share/doc/<package>/, its dpkg record under
# /var/lib/dpkg/status.d/ (as distroless records its own, so image scanners see
# it) and a line in /usr/share/velvet/runtime-packages.txt. nice and ionice are
# copied alone, without the rest of coreutils and util-linux: the server runs
# software pHash frame grabs through them at idle priority.
#
# check runs in a Debian trixie stage holding the assembled image at <rootfs>.
# It rebuilds the dynamic linker's cache for the copied libraries (written to
# <out>/etc/ld.so.cache, which the image ships, so the image is the root
# filesystem checked here), then runs the image's own dynamic linker in a
# chroot on every ELF file in it and fails on any library or symbol version it
# cannot find. It also fails if the image holds a shell, apt, dpkg or busybox,
# or a recorded package without its copyright notice.
set -eu
export LC_ALL=C

triplet=$(uname -m)-linux-gnu

# Packages whose files the image needs from Debian, beyond the distroless base.
# Intel's iHD driver, gmmlib, libva and VPL runtime are built from source on
# amd64 instead; Debian's must never be installed next to them.
case "${TARGETARCH:-}" in
amd64) gpu="mesa-va-drivers" ;;
arm64) gpu="mesa-va-drivers" ;;
*) echo "$0: no GPU runtime list for TARGETARCH=${TARGETARCH:-}" >&2; exit 1 ;;
esac
# Built from source, never copied from Debian.
debian_forbidden="intel-media-va-driver intel-media-va-driver-non-free libigdgmm12 libva2 libva-drm2 libmfx-gen1.2"
built=/opt/velvet-media

is_elf() {
	[ -f "$1" ] && [ ! -L "$1" ] && [ "$(head -c 4 "$1" | od -An -tx1 | tr -d ' \n')" = 7f454c46 ]
}

# The libraries the dynamic linker resolves for one ELF file, one per line.
resolved_libraries() {
	"/usr/lib/$triplet/$(basename "$loader")" --list "$1" 2>/dev/null |
		awk '$2 == "=>" && $3 ~ /^\// { print $3 } $1 ~ /^\// { print $1 }'
}

# The package that owns path, through its canonical /usr spelling or the
# merged-/usr alias dpkg may have recorded.
owner() {
	canonical=$(readlink -f "$1")
	for candidate in "$canonical" "${canonical#/usr}"; do
		# "package[, package...]: path"; the first package.
		if package=$(dpkg-query --search "$candidate" 2>/dev/null | sed -n '1{s/: .*//;s/,.*//;p;}') && [ -n "$package" ]; then
			echo "$package"
			return 0
		fi
	done
	echo "$0: no package owns $1" >&2
	return 1
}

# Copies one path, keeping a symlink as a symlink, below the canonical
# spelling of its directory (merged /usr: /lib is /usr/lib).
copy_path() {
	directory=$(readlink -f "$(dirname "$1")")
	mkdir -p "$out$directory"
	cp -a "$1" "$out$directory/"
}

collect() {
	base_status=$1 out=$2
	export DEBIAN_FRONTEND=noninteractive
	apt-get update
	# Debian fixes released since the pinned base image.
	apt-get upgrade -y --no-install-recommends
	work=$(mktemp -d)
	dpkg-query -W -f '${binary:Package}\n' | sort >"$work/before"
	# shellcheck disable=SC2086 # word list
	apt-get install -y --no-install-recommends $gpu
	rm -rf /var/lib/apt/lists/*
	dpkg-query -W -f '${binary:Package}\n' | sort >"$work/after"
	loader=$(find "/usr/lib/$triplet" -maxdepth 1 -name 'ld-linux-*.so.*' | sort | sed -n 1p)

	# The packages apt installed for the runtimes, and the owners of every
	# library in the closure of their ELF files (a driver may be a link to
	# another object) and of nice and ionice. The linker lists a file's whole
	# closure, so libraries trixie-slim already had (libtinfo, liblzma) are found.
	comm -13 "$work/before" "$work/after" | sed 's/:.*//' >"$work/packages"
	: >"$work/roots"
	while IFS= read -r package; do
		# Listed first: dash has no pipefail, so a failing dpkg-query piped
		# into the loop would drop the package's files unseen.
		dpkg-query -L "$package" >"$work/files" || { echo "$0: cannot list $package" >&2; exit 1; }
		while IFS= read -r path; do
			target=$(readlink -f "$path") || continue
			if is_elf "$target"; then echo "$target"; fi
		done <"$work/files" >>"$work/roots"
	done <"$work/packages"
	[ -s "$work/roots" ] || { echo "$0: the GPU runtimes have no ELF files" >&2; exit 1; }
	# The runtimes built from source, whose own libraries are not Debian's.
	# (The list is written first: dash has no pipefail, so a find piped into
	# the loop could fail unseen.)
	if [ -d "$built" ]; then
		find "$built" -type f >"$work/built"
		while IFS= read -r path; do
			if is_elf "$path"; then echo "$path"; fi
		done <"$work/built" >>"$work/roots"
	fi
	echo /usr/bin/nice >>"$work/roots"
	echo /usr/bin/ionice >>"$work/roots"
	while IFS= read -r root; do
		resolved_libraries "$root"
	done <"$work/roots" | sort -u >"$work/libraries"
	while IFS= read -r library; do
		case "$library" in "$built"/*) continue ;; esac
		owner "$library" | sed 's/:.*//'
	done <"$work/libraries" >>"$work/packages"

	# Less what the distroless base already ships (its records are named by
	# package, some with an architecture suffix).
	find "$base_status" -maxdepth 1 -type f ! -name '*.md5sums' -exec basename {} \; | sed 's/:.*//' | sort -u >"$work/base"
	sort -u "$work/packages" | comm -23 - "$work/base" >"$work/copied"
	[ -s "$work/copied" ] || { echo "$0: nothing to copy" >&2; exit 1; }
	for package in $debian_forbidden; do
		if grep -qx "$package" "$work/copied"; then
			echo "$0: Debian's $package would ship beside the source-built Intel stack" >&2
			exit 1
		fi
	done

	mkdir -p "$out/var/lib/dpkg/status.d" "$out/usr/share/velvet" "$out/usr/share/doc"
	while IFS= read -r package; do
		dpkg-query -L "$package" >"$work/files" || { echo "$0: cannot list $package" >&2; exit 1; }
		while IFS= read -r path; do
			case "$path" in
			/usr/share/doc/* | /usr/share/man/* | /usr/share/info/* | /usr/share/lintian/* | /usr/share/bug/* | /usr/share/doc-base/*) continue ;;
			esac
			if [ -L "$path" ] || { [ -e "$path" ] && [ ! -d "$path" ]; }; then
				copy_path "$path"
			fi
		done <"$work/files"
		install_record "$package"
	done <"$work/copied"
	# nice and ionice alone, with their packages' records and notices. The
	# records name the whole package's version (what a scanner matches); their
	# checksums list only the file the image ships.
	grep -qx coreutils "$work/base" || install_record coreutils usr/bin/nice
	grep -qx util-linux "$work/base" || install_record util-linux usr/bin/ionice
	copy_path /usr/bin/nice
	copy_path /usr/bin/ionice
	{
		cat "$work/copied"
		for package in coreutils util-linux; do
			grep -qx "$package" "$work/base" || echo "$package"
		done
	} | sort -u | while IFS= read -r package; do
		dpkg-query -W -f '${Package}=${Version}\n' "$package"
	done >"$out/usr/share/velvet/runtime-packages.txt"

	# Debian's linker configuration, which distroless leaves out (it ships only
	# ld.so.conf.d): the NVIDIA container toolkit adds its libraries there.
	mkdir -p "$out/etc"
	echo 'include /etc/ld.so.conf.d/*.conf' >"$out/etc/ld.so.conf"

	# LIBVA_DRIVERS_PATH: one directory under a fixed path holding every VAAPI
	# driver, Mesa's as links to Debian's and, on amd64, the iHD driver the
	# Intel stage installs beside them. libva picks the driver from the render
	# node's kernel driver (i915 or xe: iHD; amdgpu: radeonsi), so the image
	# sets no LIBVA_DRIVER_NAME.
	mkdir -p "$out$built/dri"
	for driver in "/usr/lib/$triplet/dri/"*_drv_video.so; do
		ln -s "$driver" "$out$built/dri/$(basename "$driver")"
	done
	rm -rf "$work"
}

# The copyright notice and dpkg record of one copied package. Every package
# the image redistributes must carry its notice. With a second argument, the
# checksums keep only that one file, for a package the image takes one file of.
install_record() {
	package=$1 only=${2:-}
	notice=/usr/share/doc/$package/copyright
	[ -f "$notice" ] || { echo "$0: $package has no $notice" >&2; exit 1; }
	mkdir -p "$out/usr/share/doc/$package"
	cp -L "$notice" "$out$notice"
	dpkg-query --status "$package" >"$out/var/lib/dpkg/status.d/$package"
	for sums in "/var/lib/dpkg/info/$package.md5sums" "/var/lib/dpkg/info/$package:$(dpkg --print-architecture).md5sums"; do
		[ -f "$sums" ] || continue
		if [ -n "$only" ]; then
			grep -E "^[0-9a-f]{32}  $only\$" "$sums" >"$out/var/lib/dpkg/status.d/$package.md5sums" || {
				echo "$0: $package lists no checksum for /$only" >&2
				exit 1
			}
		else
			cp "$sums" "$out/var/lib/dpkg/status.d/$package.md5sums"
		fi
	done
}

check() {
	rootfs=$1 out=$2
	failed=0
	for forbidden in bin/sh usr/bin/sh bin/bash usr/bin/bash bin/dash usr/bin/dash usr/bin/busybox bin/busybox \
		usr/bin/apt usr/bin/apt-get usr/bin/dpkg usr/bin/dpkg-query usr/bin/env usr/bin/perl; do
		if [ -e "$rootfs/$forbidden" ] || [ -L "$rootfs/$forbidden" ]; then
			echo "$0: the image ships /$forbidden" >&2
			failed=1
		fi
	done
	while IFS='=' read -r package version; do
		[ -n "$version" ] && [ -f "$rootfs/usr/share/doc/$package/copyright" ] &&
			[ -f "$rootfs/var/lib/dpkg/status.d/$package" ] || {
			echo "$0: $package is recorded without its version, copyright notice or dpkg record" >&2
			failed=1
		}
	done <"$rootfs/usr/share/velvet/runtime-packages.txt"

	# The linker cache the image ships, for libraries opened by name
	# (the oneVPL runtime) and those the NVIDIA container toolkit adds.
	ldconfig -r "$rootfs"
	loader=$(cd "$rootfs" && find "usr/lib/$triplet" -maxdepth 1 -name 'ld-linux-*.so.*' | sort | sed -n 1p)
	[ -n "$loader" ] || { echo "$0: the image has no dynamic linker" >&2; exit 1; }
	mkdir -p "$out/etc" "$out/usr/share/velvet"
	report=$out/usr/share/velvet/runtime-closure.txt
	: >"$report"
	checked=0
	# Every ELF file in the image, through the image's own dynamic linker.
	find "$rootfs" -xdev -type f ! -path "$rootfs/proc/*" ! -path "$rootfs/sys/*" ! -path "$rootfs/dev/*" | sort >"$out/files"
	while IFS= read -r file; do
		is_elf "$file" || continue
		path=${file#"$rootfs"}
		# A static program (FFmpeg links glibc, the Go binaries nothing) has
		# no dynamic segment; the loader cannot list itself.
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

	# Libraries FFmpeg's static libva and oneVPL dispatcher open by path or name,
	# each through LIBVA_DRIVERS_PATH (/opt/velvet-media/dri).
	for driver in radeonsi_drv_video.so nouveau_drv_video.so virtio_gpu_drv_video.so; do
		[ -f "$rootfs/usr/lib/$triplet/dri/$driver" ] || { echo "$0: the image has no $driver" >&2; failed=1; }
		[ "$(readlink "$rootfs$built/dri/$driver")" = "/usr/lib/$triplet/dri/$driver" ] ||
			{ echo "$0: $built/dri/$driver does not lead to Mesa's driver" >&2; failed=1; }
	done
	for package in $debian_forbidden; do
		[ ! -f "$rootfs/var/lib/dpkg/status.d/$package" ] ||
			{ echo "$0: the image ships Debian's $package" >&2; failed=1; }
	done
	if [ "${TARGETARCH:-}" = amd64 ]; then
		[ -f "$rootfs$built/dri/iHD_drv_video.so" ] && [ ! -L "$rootfs$built/dri/iHD_drv_video.so" ] ||
			{ echo "$0: the image has no source-built iHD driver" >&2; failed=1; }
		[ ! -e "$rootfs/usr/lib/$triplet/dri/iHD_drv_video.so" ] ||
			{ echo "$0: the image ships a second iHD driver" >&2; failed=1; }
		# FFmpeg's oneVPL dispatcher searches fixed system directories only.
		[ "$(readlink "$rootfs/usr/lib/$triplet/libmfx-gen.so.1.2")" = "$built/lib/libmfx-gen.so.1.2" ] ||
			{ echo "$0: /usr/lib/$triplet/libmfx-gen.so.1.2 does not lead to the built VPL runtime" >&2; failed=1; }
		[ "$(readlink "$rootfs/usr/lib/$triplet/libmfx-gen")" = "$built/lib/libmfx-gen" ] &&
			[ -f "$rootfs$built/lib/libmfx-gen/enctools.so" ] ||
			{ echo "$0: the VPL runtime's encode tools are not beside the path it is opened by" >&2; failed=1; }
		for library in libmfx-gen.so.1.2 libva.so.2 libva-drm.so.2 libigdgmm.so.12; do
			ldconfig -C "$rootfs/etc/ld.so.cache" -p | grep -q " $built/lib/$library\$" ||
				{ echo "$0: the linker cache does not lead $library to $built/lib" >&2; failed=1; }
		done
		[ -f "$rootfs/usr/share/velvet/intel-media-stack.lock.json" ] &&
			[ -f "$rootfs/usr/share/velvet/intel-media-stack.cdx.json" ] ||
			{ echo "$0: the image does not record its Intel media stack (lock and SBOM)" >&2; failed=1; }
		# Every licence text the lock lists, at its path and with its SHA-256.
		expected=$(mktemp)
		if jq -r '.components[] | .name as $name | .licenseFiles[] | "\(.sha256)  \($name)/\(.path)"' \
			"$rootfs/usr/share/velvet/intel-media-stack.lock.json" >"$expected" && [ -s "$expected" ]; then
			(cd "$rootfs/usr/share/licenses/velvet-server/intel-media" && sha256sum --check --strict --quiet) <"$expected" ||
				{ echo "$0: the Intel stack's licence texts are not all the lock lists" >&2; failed=1; }
		else
			echo "$0: cannot read the licence files the Intel stack's lock lists" >&2
			failed=1
		fi
		rm -f "$expected"
	fi
	[ "$failed" = 0 ] || exit 1
	cp "$rootfs/etc/ld.so.cache" "$out/etc/ld.so.cache"
	echo "runtime-rootfs: $checked dynamic ELF files load in the image"
}

[ "$#" -eq 3 ] || { echo "usage: $0 collect <base-status.d> <out> | check <rootfs> <out>" >&2; exit 2; }
command=$1 out=$3
case "$command" in
collect) collect "$2" "$3" ;;
check) check "$2" "$3" ;;
*) echo "usage: $0 collect <base-status.d> <out> | check <rootfs> <out>" >&2; exit 2 ;;
esac
