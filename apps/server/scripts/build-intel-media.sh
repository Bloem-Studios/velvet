#!/bin/sh
# Builds Intel's media stack from pinned upstream source for the server image
# (Dockerfile stage intel-media-amd64), as jellyfin-ffmpeg does, instead of
# taking Debian's packages (docs/intel-media-stack.md).
#
#   build-intel-media.sh <lock> <sbom> <sources> <out>
#
# <lock> is media/intel-media-stack.lock.json, <sbom> the CycloneDX inventory of
# the same components (media/intel-media-stack.cdx.json, checked against the
# lock here), <sources> the directory the Dockerfile ADDed each component's
# archive to (named by its "archive" field, already checked against its SHA-256
# by BuildKit), <out> the tree copied onto the image's root filesystem. In build
# order:
#   - gmmlib: Intel's graphics memory management library (libigdgmm.so.12);
#   - libva: the VA-API loader (libva.so.2, libva-drm.so.2), DRM only, for the
#     QSV runtime (FFmpeg links its own libva statically);
#   - media-driver: the iHD VA-API driver, the free-kernel build Debian ships as
#     intel-media-va-driver (ENABLE_NONFREE_KERNELS=OFF);
#   - vpl-gpu-rt: Intel's VPL GPU runtime for QSV (libmfx-gen.so.1.2), with
#     upstream's and Debian's defaults (no AENC extension), no OpenCL, tools or
#     tests.
# Everything installs under /opt/velvet-media: libraries in lib/ (each with a
# RUNPATH to it, and in the image's linker cache through
# /etc/ld.so.conf.d/velvet-media.conf), the driver in dri/ (LIBVA_DRIVERS_PATH).
# FFmpeg's static oneVPL dispatcher looks for libmfx-gen.so.1.2 only in fixed
# system directories, so /usr/lib/x86_64-linux-gnu holds a link to it (and to
# the libmfx-gen/ directory of encode tools the runtime opens beside it). Each
# component's license texts, checked against the SHA-256 the lock records, go to
# /usr/share/licenses/velvet-server/intel-media/<component>/, with a SHA256SUMS
# naming every one; the lock and the SBOM go to /usr/share/velvet/.
#
# Every component is compiled with Debian's hardening flags and the build fails
# unless they took effect: each compile command carries _FORTIFY_SOURCE at
# Debian's level, optimization and a stack protector, and each shipped library
# is linked with full RELRO (GNU_RELRO and BIND_NOW), imports glibc's fortified
# functions and carries no debug information or symbol table.
#
# No loop here reads a pipe. dash has no pipefail, so in `producer | while ...`
# a failing producer (find, readelf, a lock lookup) feeds the loop nothing and
# the build would pass; every list is written to a file first, where set -e
# sees the producer fail, and the loop reads that file in this shell.
set -eu
export LC_ALL=C

prefix=/opt/velvet-media

fail() {
	echo "$0: $*" >&2
	exit 1
}

# One field of one component, or every component's name.
field() {
	python3 -I -c 'import json, sys
lock = json.load(open(sys.argv[1]))
if len(sys.argv) == 2:
    print("\n".join(c["name"] for c in lock["components"]))
else:
    print(next(c for c in lock["components"] if c["name"] == sys.argv[2])[sys.argv[3]])' "$lock" "$@"
}

# The license files of one component as sha256sum --check lines.
licence_sums() {
	python3 -I -c 'import json, sys
lock = json.load(open(sys.argv[1]))
component = next(c for c in lock["components"] if c["name"] == sys.argv[2])
for entry in component["licenseFiles"]:
    print(entry["sha256"] + "  " + entry["path"])' "$lock" "$1"
}

# install_licences <name> <source tree> <destination>: checks the component's
# license files against the lock and copies each one, keeping its path.
install_licences() {
	sums=$work/$1.licences
	licence_sums "$1" >"$sums"
	[ -s "$sums" ] || fail "the lock lists no license file for $1"
	(cd "$2" && sha256sum --check --strict --quiet) <"$sums" || fail "$1's license files differ from the lock"
	while read -r _ path; do
		mkdir -p "$3/$(dirname "$path")"
		cp "$2/$path" "$3/$path"
	done <"$sums"
}

# copy_libraries <from> <to>: every shared library and the runtime's encode
# tools, without headers, pkg-config files, static libraries or development
# links.
copy_libraries() {
	(cd "$1" && find . \( -name '*.so.*' -o -path './libmfx-gen/*.so' \) \( -type f -o -type l \)) >"$work/libraries.found"
	sort "$work/libraries.found" >"$work/libraries"
	[ -s "$work/libraries" ] || fail "$1 holds no shared library"
	while IFS= read -r library; do
		install -d "$2/$(dirname "$library")"
		cp -a "$1/$library" "$2/$library"
	done <"$work/libraries"
}

# check_stripped <list>: no listed file keeps debug sections or a symbol table.
check_stripped() {
	problems=0
	while IFS= read -r library; do
		readelf --section-headers --wide "$library" >"$work/sections" || fail "readelf cannot read $library"
		if grep -q -E ' \.(debug_|symtab )' "$work/sections"; then
			echo "$0: $library ships unstripped" >&2
			problems=1
		fi
	done <"$1"
	[ "$problems" = 0 ] || exit 1
}

# check_hardened <list>: every listed file is linked with full RELRO, as
# Debian's LDFLAGS (-z relro -z now) ask: a GNU_RELRO segment, and BIND_NOW in
# its dynamic section (DT_FLAGS BIND_NOW or DT_FLAGS_1 NOW), so the GOT is
# resolved at load and then made read-only.
check_hardened() {
	problems=0
	while IFS= read -r library; do
		readelf --program-headers --wide "$library" >"$work/segments" || fail "readelf cannot read $library"
		readelf --dynamic --wide "$library" >"$work/dynamic" || fail "readelf cannot read $library"
		grep -q -w GNU_RELRO "$work/segments" || {
			echo "$0: $library has no GNU_RELRO segment (not linked with -z relro)" >&2
			problems=1
		}
		grep -q -E '\(FLAGS\).*BIND_NOW|\(FLAGS_1\).*[[:space:]]NOW' "$work/dynamic" || {
			echo "$0: $library is not BIND_NOW (not linked with -z now)" >&2
			problems=1
		}
	done <"$1"
	[ "$problems" = 0 ] || exit 1
}

# check_fortify_imports <list>: every listed library imports at least one of
# glibc's checking functions (__memcpy_chk, __snprintf_chk, ...). With
# _FORTIFY_SOURCE the compiler calls them wherever it cannot prove a copy or a
# format fits its buffer, so a large library that imports none was not
# compiled with it. This is evidence from the binary, but only for a library
# that makes such calls: a small one can import none even with the flag, so
# check_compile_flags, on every compile command, is the main check. It does
# not tell level 2 from 3 either.
check_fortify_imports() {
	problems=0
	while IFS= read -r library; do
		readelf --dyn-syms --wide "$library" >"$work/symbols" || fail "readelf cannot read $library"
		grep -q -E ' UND __[A-Za-z0-9_]+_chk(@|$)' "$work/symbols" || {
			echo "$0: $library imports no fortified glibc function (_FORTIFY_SOURCE did not take effect)" >&2
			problems=1
		}
	done <"$1"
	[ "$problems" = 0 ] || exit 1
}

# check_compile_flags <build directory> <level>: the most direct evidence that
# the flags reached the compiler, and the most reliable, because it is the
# command line itself rather than what a project's CMake cache says. Every C
# and C++ compile command the build ran (compile_commands.json, which CMake
# writes with CMAKE_EXPORT_COMPILE_COMMANDS and Meson always writes) must end
# up with _FORTIFY_SOURCE at <level>, an optimization level above -O0 (fortify
# needs one) and a stack protector. "End up" means the last definition and the
# last -O and -fstack-protector option on the line win, as they do for the
# compiler: a project adding its own -D_FORTIFY_SOURCE=2 after Debian's flags
# would fail here.
check_compile_flags() {
	python3 -I - "$1/compile_commands.json" "$2" <<'EOF' || fail "$1 compiled without Debian's hardening flags"
import json, shlex, sys

path, level = sys.argv[1], sys.argv[2]
protectors = {"-fstack-protector", "-fstack-protector-strong", "-fstack-protector-all", "-fno-stack-protector", "-fstack-protector-explicit"}
counts = {}
bad = []
for entry in json.load(open(path)):
    if not entry["file"].endswith((".c", ".cc", ".cpp", ".cxx")):
        continue
    arguments = entry.get("arguments") or shlex.split(entry["command"])
    fortify = optimisation = protector = None
    for argument in arguments:
        for option in argument[4:].split(",") if argument.startswith("-Wp,") else [argument]:
            if option.startswith("-D_FORTIFY_SOURCE"):
                fortify = option.partition("=")[2] or "1"
            elif option == "-U_FORTIFY_SOURCE":
                fortify = None
        if argument in protectors:
            protector = argument
        elif argument.startswith("-O"):
            optimisation = argument
    counts[protector] = counts.get(protector, 0) + 1
    if fortify != level or optimisation in (None, "-O0") or protector not in ("-fstack-protector-strong", "-fstack-protector-all"):
        bad.append("%s: _FORTIFY_SOURCE=%s, %s, %s" % (entry["file"], fortify, optimisation, protector))
if not counts:
    sys.exit("%s: no C or C++ compile command" % path)
for line in bad[:20]:
    print(line, file=sys.stderr)
if bad:
    sys.exit("%s: %d compile commands lack _FORTIFY_SOURCE=%s, optimization or a strong stack protector" % (path, len(bad), level))
print("%s: %d compile commands with _FORTIFY_SOURCE=%s (%s)" % (path, sum(counts.values()), level,
      ", ".join("%s: %d" % (k, v) for k, v in sorted(counts.items()))))
EOF
}

# check_sbom <lock> <sbom>: the SBOM lists exactly the lock's components, each
# at its pinned tag, commit and archive SHA-256, with the lock's license.
check_sbom() {
	python3 -I - "$1" "$2" <<'EOF' || fail "$2 does not match $1"
import json, sys

lock = json.load(open(sys.argv[1]))
sbom = json.load(open(sys.argv[2]))
if sbom.get("bomFormat") != "CycloneDX":
    sys.exit("not a CycloneDX document")
want = {}
for c in lock["components"]:
    repository = c["repository"].removeprefix("https://github.com/")
    want["pkg:github/%s@%s" % (repository, c["tag"])] = (c["name"], c["version"], c["commit"], c["url"], c["sha256"], c["license"])
got = {}
for c in sbom.get("components", []):
    distribution = [r for r in c.get("externalReferences", []) if r.get("type") == "distribution"]
    sha = [h["content"] for r in distribution for h in r.get("hashes", []) if h.get("alg") == "SHA-256"]
    commits = [commit["uid"] for commit in c.get("pedigree", {}).get("commits", [])]
    licences = ",".join(l.get("expression") or l.get("license", {}).get("id", "") for l in c.get("licenses", []))
    got[c.get("purl")] = (c.get("name"), c.get("version"), ",".join(commits), distribution[0]["url"] if distribution else None, ",".join(sha), licences)
if got != want:
    sys.exit("lock %s, SBOM %s" % (sorted(want.items()), sorted(got.items())))
EOF
}

# cmake_build <component> <option>...: Debian's preprocessor flags go into
# CFLAGS and CXXFLAGS, since CMake seeds CMAKE_C_FLAGS and CMAKE_CXX_FLAGS from
# those alone and never reads CPPFLAGS (Meson does), and its linker flags are
# passed for every kind of target, not left to CMake's LDFLAGS default.
cmake_build() {
	name=$1
	shift
	CFLAGS="$CFLAGS $CPPFLAGS" CXXFLAGS="$CXXFLAGS $CPPFLAGS" \
		cmake -S "$work/$name" -B "$work/$name/build" -G Ninja \
		-DCMAKE_BUILD_TYPE=Release \
		-DCMAKE_INSTALL_PREFIX="$prefix" \
		-DCMAKE_INSTALL_LIBDIR=lib \
		-DCMAKE_INSTALL_RPATH="$prefix/lib" \
		-DCMAKE_EXPORT_COMPILE_COMMANDS=ON \
		-DCMAKE_SHARED_LINKER_FLAGS="$LDFLAGS" \
		-DCMAKE_MODULE_LINKER_FLAGS="$LDFLAGS" \
		-DCMAKE_EXE_LINKER_FLAGS="$LDFLAGS" \
		"$@"
	cmake --build "$work/$name/build" --parallel "$jobs"
	check_compile_flags "$work/$name/build" "$fortify"
	cmake --install "$work/$name/build" --strip
}

main() {
	[ "$#" -eq 4 ] || { echo "usage: $0 <lock> <sbom> <sources> <out>" >&2; exit 2; }
	lock=$1 sbom=$2 sources=$3 out=$4
	jobs=$(nproc)

	# Debian's hardening and optimization flags, as its own packages build with,
	# less debug information (Debian strips it into separate -dbgsym packages;
	# the image ships none), plus bindnow: Debian's default LDFLAGS give only
	# -z relro, and full RELRO needs -z now too (hardening=+bindnow, which many
	# Debian packages turn on the same way).
	export DEB_BUILD_MAINT_OPTIONS=hardening=+bindnow
	export DEB_CFLAGS_MAINT_STRIP=-g DEB_CXXFLAGS_MAINT_STRIP=-g
	CFLAGS=$(dpkg-buildflags --get CFLAGS)
	CXXFLAGS=$(dpkg-buildflags --get CXXFLAGS)
	CPPFLAGS=$(dpkg-buildflags --get CPPFLAGS)
	LDFLAGS="$(dpkg-buildflags --get LDFLAGS) -Wl,-rpath,$prefix/lib"
	PKG_CONFIG_PATH=$prefix/lib/pkgconfig
	export CFLAGS CXXFLAGS CPPFLAGS LDFLAGS PKG_CONFIG_PATH
	fortify=$(printf '%s\n' "$CPPFLAGS" | sed -n 's/.*-D_FORTIFY_SOURCE=\([0-9]\).*/\1/p')
	[ -n "$fortify" ] || fail "dpkg-buildflags sets no _FORTIFY_SOURCE level in CPPFLAGS ($CPPFLAGS)"
	case "$LDFLAGS" in *-z,relro*-z,now* | *-z,now*-z,relro*) ;; *) fail "dpkg-buildflags' LDFLAGS lack -z,relro and -z,now ($LDFLAGS)" ;; esac

	work=$(mktemp -d)
	check_sbom "$lock" "$sbom"
	field >"$work/components"
	[ -s "$work/components" ] || fail "the lock names no component"
	licences=$out/usr/share/licenses/velvet-server/intel-media
	while IFS= read -r name; do
		archive=$(field "$name" archive)
		mkdir -p "$work/$name"
		tar -xf "$sources/$archive" -C "$work/$name" --strip-components=1
		install_licences "$name" "$work/$name" "$licences/$name"
		sed "s|  |  $name/|" "$work/$name.licences" >>"$work/SHA256SUMS"
	done <"$work/components"

	# gmmlib's own Linux.cmake adds a plain -fstack-protector after Debian's
	# flags (add_compile_options, with no option to turn it off), and GCC keeps
	# the last protector, so Debian's -fstack-protector-strong would be lost for
	# every gmmlib unit. Its two exact list items (x86 and aarch64) become
	# -fstack-protector-strong; the build fails if upstream moves them.
	gmm_flags=$work/gmmlib/Source/GmmLib/Linux.cmake
	hits=$(grep -c '^[[:space:]]*-fstack-protector$' "$gmm_flags") || hits=0
	[ "$hits" -eq 2 ] || fail "gmmlib's stack protector moved: expected two exact -fstack-protector lines in $gmm_flags, found $hits"
	sed -i -E 's/^([[:space:]]*)-fstack-protector$/\1-fstack-protector-strong/' "$gmm_flags"
	cmake_build gmmlib -DRUN_TEST_SUITE=OFF

	meson setup "$work/libva/build" "$work/libva" \
		--prefix="$prefix" --libdir=lib --buildtype=release \
		-Ddriverdir="$prefix/dri" -Ddisable_drm=false \
		-Dwith_x11=no -Dwith_glx=no -Dwith_wayland=no -Dwith_win32=no -Denable_docs=false
	meson compile -C "$work/libva/build" -j "$jobs"
	check_compile_flags "$work/libva/build" "$fortify"
	meson install -C "$work/libva/build" --strip

	# The free-kernel build: fixed-function decode, encode and video processing
	# plus the open-source media kernels; never Intel's closed kernel binaries.
	# MEDIA_BUILD_HARDENING=OFF drops only the driver's own hardening flags,
	# -fstack-protector and -D_FORTIFY_SOURCE=2, which it adds after Debian's
	# and so would weaken them: Debian's -fstack-protector-strong and
	# _FORTIFY_SOURCE level apply instead, and its link flags keep -z relro -z
	# now.
	cmake_build media-driver \
		-DENABLE_KERNELS=ON \
		-DENABLE_NONFREE_KERNELS=OFF \
		-DBUILD_KERNELS=OFF \
		-DBUILD_CMRTLIB=OFF \
		-DENABLE_PRODUCTION_KMD=OFF \
		-DINSTALL_DRIVER_SYSCONF=OFF \
		-DMEDIA_RUN_TEST_SUITE=OFF \
		-DMEDIA_BUILD_FATAL_WARNINGS=OFF \
		-DMEDIA_BUILD_HARDENING=OFF \
		-DLIBVA_DRIVERS_PATH="$prefix/dri" \
		-DARCH=64

	cmake_build vpl-gpu-rt \
		-DBUILD_RUNTIME=ON \
		-DBUILD_TESTS=OFF \
		-DBUILD_TOOLS=OFF \
		-DBUILD_TUTORIALS=OFF \
		-DMFX_ENABLE_AENC=OFF \
		-DENABLE_OPENCL=OFF

	# The shipped tree.
	install -d "$out$prefix/lib" "$out$prefix/dri"
	cp -a "$prefix/dri/iHD_drv_video.so" "$out$prefix/dri/"
	copy_libraries "$prefix/lib" "$out$prefix/lib"
	find "$out$prefix" -type f -name '*.so*' >"$work/shipped"
	[ -s "$work/shipped" ] || fail "nothing to ship in $out$prefix"
	# Stripped as Debian's dh_strip strips a shared library (CMake's install
	# --strip does not reach every target the projects install).
	while IFS= read -r library; do
		strip --strip-unneeded --remove-section=.comment --remove-section=.note "$library"
	done <"$work/shipped"
	check_stripped "$work/shipped"
	check_hardened "$work/shipped"
	# The driver, libva and the VPL runtime import checked functions as built.
	# gmmlib, libva-drm and the encode tools import none even with the flag
	# (every one of their compile commands carries it; check_compile_flags).
	for library in dri/iHD_drv_video.so lib/libva.so.2 lib/libmfx-gen.so.1.2; do
		readlink -f "$out$prefix/$library"
	done >"$work/fortified"
	check_fortify_imports "$work/fortified"
	for required in libigdgmm.so.12 libva.so.2 libva-drm.so.2 libmfx-gen.so.1.2; do
		[ -e "$out$prefix/lib/$required" ] || fail "the build installed no $required"
	done
	find "$out$prefix" -name '*.a' -o -name '*.la' >"$work/static"
	[ ! -s "$work/static" ] || fail "static libraries would ship: $(tr '\n' ' ' <"$work/static")"
	# The driver must be the free-kernel build (it then compiles with
	# -D_FULL_OPEN_SOURCE), and the runtime keeps upstream's AENC default (off).
	grep -qx 'ENABLE_NONFREE_KERNELS:BOOL=OFF' "$work/media-driver/build/CMakeCache.txt" ||
		fail "the iHD driver was not configured without its non-free kernels"
	grep -qx 'MFX_ENABLE_AENC:BOOL=OFF' "$work/vpl-gpu-rt/build/CMakeCache.txt" ||
		fail "the VPL runtime was configured with AENC"
	install -d "$out/etc/ld.so.conf.d" "$out/usr/lib/x86_64-linux-gnu" "$out/usr/share/velvet"
	echo "$prefix/lib" >"$out/etc/ld.so.conf.d/velvet-media.conf"
	ln -s "$prefix/lib/libmfx-gen.so.1.2" "$out/usr/lib/x86_64-linux-gnu/libmfx-gen.so.1.2"
	# The runtime loads its encode tools from libmfx-gen/ beside the path it was
	# opened by, which is that link.
	[ -f "$prefix/lib/libmfx-gen/enctools.so" ] || fail "the build installed no enctools.so"
	ln -s "$prefix/lib/libmfx-gen" "$out/usr/lib/x86_64-linux-gnu/libmfx-gen"
	cp "$lock" "$out/usr/share/velvet/intel-media-stack.lock.json"
	cp "$sbom" "$out/usr/share/velvet/intel-media-stack.cdx.json"
	# Every license text, by the path runtime-rootfs.sh check verifies.
	cp "$work/SHA256SUMS" "$licences/SHA256SUMS"
	(cd "$licences" && sha256sum --check --strict --quiet SHA256SUMS) || fail "the installed license texts differ from the lock"
	# Read-only, as FFmpeg's license texts are.
	find "$licences" -type d -exec chmod 0555 {} +
	find "$licences" -type f -exec chmod 0444 {} +
	rm -rf "$work"
	echo "build-intel-media: $(field | tr '\n' ' ')built into $prefix"
}

# The contract tests (internal/deployment) source the script with this set to
# run one function against a failure they arrange.
[ "${BUILD_INTEL_MEDIA_FUNCTIONS_ONLY:-}" = 1 ] || main "$@"
