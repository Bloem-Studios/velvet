# Packaged media runtime notice

Velvet's official container and direct-install artifacts include FFmpeg 8.1 (`ffmpeg` and
`ffprobe`, version `n8.1.3-27-g8dca1586f4`): upstream FFmpeg's `release/8.1` branch at commit
`8dca1586f4`, without patches, as built by BtbN FFmpeg-Builds
(<https://github.com/BtbN/FFmpeg-Builds>) for the `linux64-gpl` and `linuxarm64-gpl` targets with
the `8.1` addin. The binaries are downloaded from that project's `autobuild-2026-10-31-12-59`
release and pinned by SHA-256; Velvet does not compile or modify them. The release artifacts,
their digests, the build recipe commit (`5031c6f1082414e53688d39e521849905071070d`) and every
library it links are recorded in `internal/buildinfo/ffmpeg.lock.json`, which is embedded in
official packages and installed at `/usr/share/velvet/ffmpeg.lock.json`.

## Licence

The packaged FFmpeg is configured with `--enable-gpl --enable-version3` and is distributed under
`GPL-3.0-or-later`. The GNU GPL version 3 text that accompanies the build is installed at
`/usr/share/licenses/velvet-server/FFmpeg-COPYING.GPLv3`.

It contains no nonfree parts. It is configured without `--enable-nonfree` and with
`--disable-libfdk-aac`, and contains none of the libraries upstream FFmpeg treats as nonfree
(`libfdk_aac`, `decklink`, `libtls`, `libnpp`, the CUDA `nvcc` filters). Upstream FFmpeg and the
FSF treat the Fraunhofer FDK AAC licence as incompatible with the GPL, so fdk-aac is excluded. The
image build checks the shipped binary itself (`-buildconf`, `-encoders`, `-decoders`) and fails if
any of that changes. OpenSSL 3 (`Apache-2.0`) is included; upstream FFmpeg allows it with a GPL
build only under `--enable-version3`, which is why the build is GPLv3.

FFmpeg is statically linked with the libraries listed in the lock file, each under its own licence
(recorded there with its source repository and pinned revision). They include GPL-2.0-or-later
components (among them x264, x265, xvid, davs2, xavs2, rubberband, vid.stab, frei0r, fftw3, zvbi,
libdvdread, libdvdnav and libdvdcss), LGPL components (among them libass, libbluray, libplacebo,
fribidi, LAME, soxr, twolame, glib, cairo, pango and librsvg), and permissively licensed ones (among
them dav1d, libvpx, libaom, SVT-AV1, rav1e, opus, libwebp, libjxl, OpenSSL, libva, libvpl and
zlib). All are compatible with distribution under `GPL-3.0-or-later`.

The licence texts and copyright notices of FFmpeg and of everything its build puts in the binary
are installed with the binaries, read-only, at `/usr/share/licenses/velvet-server/ffmpeg/<library>/`
(in the direct-install archive, `share/licenses/ffmpeg/<library>/`). That is every lock entry that is
linked or compiled in from headers: the libraries above, the sub-dependencies their build recipes
fetch themselves (gnulib in libiconv, the OpenCL ICD loader, glslang, SPIRV-Tools and SPIRV-Headers
through shaderc, highway in libjxl, fast_float, glad and Vulkan-Headers in libplacebo, TF-PSA-Crypto in
mbedtls, gvdb in glib, graphengine in zimg), and the Rust crates rav1e and librsvg link, each from the
`.crate` file the lock pins by SHA-256. For each: its `COPYING`, `LICENSE`, `NOTICE`, `COPYRIGHT` and
`PATENTS` files, a REUSE `LICENSES/` directory, the licence files of code vendored inside its tree, and
its `AUTHORS` where its licence names its authors there, at their original paths and as they read at
the pinned revision. Build-only tools and libraries the binary does not link (util-macros, xcb-proto,
xorgproto, xtrans, libpsl, nghttp2, nghttp3, ngtcp2) ship nothing. `media/ffmpeg-licenses.lock.json`
lists every file with its revision and SHA-256, and the image build fails if any differs.

Four entries have no licence file at their pinned revision; their notice is the text they carry
instead: libglvnd (the licence section of its `README.md`), the AviSynth+ headers (the licence comment
that opens `avisynth_c.h`), nv-codec-headers (the licence comment that opens `nvEncodeAPI.h`) and the
selectors crate (the MPL-2.0 notice that opens its `lib.rs`). Two crates are packaged without their
licence file, which is taken from their source repository at the commit they were released from:
av-metrics and profiling.

Some included codecs carry patent licences or patent considerations of their own: libaom, rav1e
and SVT-AV1 are distributed with the AOM patent licence 1.0; openh264 is built from source, so
Cisco's patent licence, which covers only Cisco's own binaries, does not apply to it. libdvdcss is
free software but reads CSS-protected discs, which some jurisdictions restrict.

## Corresponding source

The complete corresponding source of the packaged FFmpeg is upstream FFmpeg at the commit above
(<https://git.ffmpeg.org/ffmpeg.git>), the BtbN FFmpeg-Builds recipe at the commit above, and each
library at the revision the lock file records. Velvet Project does not claim ownership of FFmpeg
or of those libraries, and does not relicense them under Velvet's AGPL licence.

## GPU runtimes

The container image is built on Google's distroless `cc-debian13` base, whose Debian packages
(glibc, libgcc, libstdc++, OpenSSL, CA certificates, time zones and a few more) carry their copyright
notices at `/usr/share/doc/<package>/copyright`. It also ships Debian trixie's VAAPI driver for Mesa
devices, `mesa-va-drivers` (MIT; AMD and other Mesa devices), which the packaged FFmpeg opens when a
device is present, with every Debian package its libraries load (among them LLVM and libdrm), and
the `nice` and `ionice` programs of coreutils and util-linux. Each of those packages is listed with
its version in `/usr/share/velvet/runtime-packages.txt`, and its copyright notice, which names its
licences, is installed at `/usr/share/doc/<package>/copyright`; their corresponding source is Debian
trixie's source package of that version. NVIDIA's CUDA, NVDEC and NVENC libraries and AMD's AMF
runtime are not shipped: they come from the host's driver.

On amd64 the image also ships Intel's media stack, built from upstream source (`docs/intel-media-stack.md`):
gmmlib 22.10.2 (MIT), libva 2.24.1 (MIT), the Intel Media Driver for VAAPI (iHD) 26.3.5 in its
free-kernel build (MIT and BSD-3-Clause, with the third-party notices it carries) and the Intel VPL GPU
runtime 26.3.5 (MIT), under `/opt/velvet-media`. Their licence texts are installed at
`/usr/share/licenses/velvet-server/intel-media/<component>/`, and their versions, archives and SHA-256
in `/usr/share/velvet/intel-media-stack.lock.json`. Their corresponding source is each project's
upstream release at the tag and commit that file records (<https://github.com/intel/gmmlib>,
<https://github.com/intel/libva>, <https://github.com/intel/media-driver>,
<https://github.com/intel/vpl-gpu-rt>); none of Intel's closed, prebuilt kernels or libraries is
built in.

## An FFmpeg you supply yourself

An operator may run their own FFmpeg instead of the packaged one by mounting it into the container
and setting `VELVET_FFMPEG_PATH` and `VELVET_FFPROBE_PATH` (see `docs/deployment.md`, "Operator-supplied
FFmpeg"). Velvet does not download, copy, bundle or redistribute such a build, in the image, in CI
artifacts or in any Compose file; obtaining it, and complying with its licence, is the operator's
responsibility.

jellyfin-ffmpeg is the common example, and the reason the packaged build is BtbN's rather than
Jellyfin's: jellyfin-ffmpeg's GPL builds link the Fraunhofer FDK AAC encoder (`libfdk_aac`), which
upstream FFmpeg treats as nonfree and incompatible with the GPL, so those builds cannot be
redistributed under the GPL and Velvet cannot ship them. Velvet reports an operator-supplied build
as such (its path, version, build configuration, and whether it is nonfree or links fdk-aac), and
this notice, the lock file and the GPL texts above describe only the packaged build.

Upstream projects: <https://ffmpeg.org/>, <https://github.com/BtbN/FFmpeg-Builds>.
