# Intel media stack in the server image

The server image builds Intel's VA-API and QSV userspace from pinned upstream source,
the way jellyfin-ffmpeg does, instead of taking Debian trixie's packages. The reason is the i915
HEVC decode hangs that Intel GPUs still hit on production hardware with Debian's driver
(`intel-media-va-driver` 25.2.3). One decode thread and one beyond-UHD slot made them rarer but
didn't stop them, and a current driver is the main remaining fix candidate. Debian 13 stays on the
25.2 driver for its whole life; the stack below is Intel's 2026Q3 release.

The record is [`media/intel-media-stack.lock.json`](../media/intel-media-stack.lock.json). The
Dockerfile's `intel-media-sources` stage pins each archive by SHA-256 (`ADD --checksum`).
[`scripts/build-intel-media.sh`](../scripts/build-intel-media.sh) builds them in the
`intel-media-amd64` stage, which runs on Debian trixie with Debian's hardening flags
(`dpkg-buildflags`). `internal/deployment/intel_media_stack_contract_test.go` holds all three
together.

## License check (redistribution)

This change depends on this check. Every component is MIT, or MIT with
BSD-3-Clause portions. All of them allow us to redistribute the built binaries in our image, as long
as the copyright notices and license texts ship with them. The image ships them at
`/usr/share/licenses/velvet-server/intel-media/<component>/`, copied from the verified source
archive and checked against the SHA-256 the lock records, so a changed license fails the build.
`runtime-rootfs.sh check` checks the shipped image again: every license file the lock lists must be
there, at its path and with its SHA-256.

| Component | Version | Upstream | Archive SHA-256 | License | Redistribute the binary? |
|---|---|---|---|---|---|
| gmmlib | `intel-gmmlib-22.10.2` (733c91a1) | <https://github.com/intel/gmmlib> | `94d0038ef92bb65b86d08f004197c56f8d81f82f9ac7a25c202a88afd653a30b` | MIT (`LICENSE.md`, also covering the bundled spdlog and sse2neon notes) | Yes, with the notice |
| libva | `2.24.1` (710eb465) | <https://github.com/intel/libva> | `eec6050b52876f229bd35e9df17cd31a06785e18e6f7990c445b584628483d67` | MIT (`COPYING`) | Yes, with the notice |
| media-driver (iHD) | `intel-media-26.3.5` (1b5e6626) | <https://github.com/intel/media-driver> | `76f41c06cefc91d57e0b7d366b7a91b8420ec77939326491795f9fb26afca7e7` | MIT AND BSD-3-Clause (`LICENSE.md`, `third-party-programs.txt`, `media_driver/media_libvpx.LICENSE`) | Yes, with the notices, **in the free-kernel build** (below) |
| vpl-gpu-rt | `intel-onevpl-26.3.5` (6fccf760) | <https://github.com/intel/vpl-gpu-rt> | `92867a0f8c09d81419102a61713e9f98dfd2af3fc9c91c6f4fb6d0c784c8e442` | MIT (`LICENSE`) | Yes, with the notice |

Not built: **libvpl**. The oneVPL dispatcher is already compiled into the packaged FFmpeg
(BtbN's static build; `internal/buildinfo/ffmpeg.lock.json`, libvpl at 674d015b, MIT, whose
license ships with FFmpeg's). The image needs only the GPU runtime the dispatcher opens.

The archives are Intel's own release tarball (libva) and GitHub's tag archives (the other three),
fetched from upstream at build time. Nothing is mirrored or vendored into this repository, and the
corresponding source is the upstream tag and commit listed above, as for FFmpeg (`media/NOTICE.md`).

### media-driver: free and non-free kernels

`ENABLE_NONFREE_KERNELS` (default ON upstream) adds Intel's closed EU shader kernels: prebuilt GPU
binaries compiled into the driver as C arrays, with no source in the repository. The files carry
Intel's MIT header, so their license text allows redistribution, but they cannot be rebuilt from
source. That is why Debian ships them separately, in its `non-free` section, as
`intel-media-va-driver-non-free` (its copyright file: "we have to move those kernels to non-free as
they come without source"). Debian's main-archive `intel-media-va-driver` is the free-kernel build
(`ENABLE_KERNELS=ON ENABLE_NONFREE_KERNELS=OFF`, with those kernel files excluded from its source).
Upstream calls these the "Full Feature Build" and the "Free Kernel Build".

What the non-free kernels add, from upstream's feature tables:
- shader-assisted ("Es", PAK + VME) encoding, and HEVC encode on Ice Lake and older;
- decode processing (SFC scaling and color conversion during decode), and AV1 decode on
  Tiger Lake and DG1;
- every video-processing feature (scaling, CSC, blending and the rest) on Broadwell to Kaby Lake;
- denoise, skin-tone and total-color control, HDR10 tone mapping and 3D LUT on every generation.

Fixed-function decode (VDBox, every codec including HEVC 8/10-bit) and low-power VDEnc encode are
the same in both builds.

**The image uses the free-kernel build**, the configuration Debian ships in main and the one the
image shipped before this change. The build fails unless CMake recorded
`ENABLE_NONFREE_KERNELS:BOOL=OFF`, and it uses the open kernels already in the source
(`BUILD_KERNELS=OFF`). This keeps today's capability: Velvet decodes on the GPU and encodes only
H.264 there (`h264_vaapi`, `h264_qsv`, probing low-power mode first; `internal/hwgraph`,
`internal/transcode/encode.go`). Generated assets encode on the CPU (libx264, MJPEG), and HDR tone
mapping runs on the CPU (zscale and tonemap). The one gap, the same as before, is GPU scaling on
Broadwell to Kaby Lake. Velvet's per-device graph probe finds it missing and falls back to CPU
scaling. The non-free build is an open owner question, not a license blocker.

### vpl-gpu-rt

The runtime builds with upstream's and Debian's defaults, less OpenCL, tools and tests. Its media
kernels (`_studio/mfx_lib/ext/genx/*`) come with their CM source, and Debian's main-archive
`libmfx-gen1.2` ships them the same way. The source tree also carries `contrib/aenc/libaenc.a`, a
prebuilt static library without source, but no build file references it. The optional AENC encode
extension (off by default, and passed as `-DMFX_ENABLE_AENC=OFF`, which the build checks) compiles
from its own source in `_studio/enctools/aenc`. Nothing prebuilt is linked.

## Build hardening

Every component builds with Debian trixie's hardening flags (`dpkg-buildflags`), plus `bindnow`
(`DEB_BUILD_MAINT_OPTIONS=hardening=+bindnow`): Debian's default LDFLAGS give only `-z relro`, and
full RELRO needs `-z now` as well. CMake seeds its compiler flags from `CFLAGS` and `CXXFLAGS` only
and never reads `CPPFLAGS`, so the script appends Debian's `CPPFLAGS` (`-D_FORTIFY_SOURCE=2` on trixie) to both
for gmmlib, the driver and the VPL runtime. It passes the linker flags for shared libraries, modules
and executables. libva builds with Meson, which reads `CPPFLAGS` itself. The driver builds with
`MEDIA_BUILD_HARDENING=OFF`. That option only adds the driver's own `-fstack-protector` and
`-D_FORTIFY_SOURCE=2` after Debian's flags. The plain protector is weaker than Debian's, and the
fortify level would override whatever Debian sets, so with the option off Debian's
`-fstack-protector-strong` and fortify level apply.

The build fails unless the flags took effect:
- **Compile commands.** Every C and C++ compile command (`compile_commands.json`) must end with
  `_FORTIFY_SOURCE` at Debian's level, an optimization level above `-O0` and a stack protector.
  "End with" means the last definition wins, as it does for the compiler. This is the main
  signal, because it reads the compiler's own command line.
- **RELRO.** Every shipped library has a `GNU_RELRO` segment and is `BIND_NOW` (`readelf`).
- **Fortified imports.** The driver, libva and the VPL runtime each import at least one of glibc's
  checking functions (`__*_chk`). This confirms in the binary that fortify reached the code. gmmlib,
  libva-drm and the encode tools import none even with the flag, so for them the compile commands
  are the evidence.
- **Stripping.** No shipped library keeps debug sections or a symbol table.

gmmlib's CMake (`Source/GmmLib/Linux.cmake`) adds a plain `-fstack-protector` after Debian's flags,
and no option turns it off, so gmmlib gets the weaker protector. The check accepts any enabled stack
protector. Restoring `-strong` for gmmlib would mean patching upstream's CMake, which this build
does not do.

## Vulnerability tracking (SBOM)

The four components are neither Debian packages nor language artifacts, so Trivy's image scan
cannot see them. [`media/intel-media-stack.cdx.json`](../media/intel-media-stack.cdx.json) is a
CycloneDX 1.5 inventory generated from the lock. It holds one component per lock entry:
- the purl `pkg:github/intel/<repo>@<tag>`;
- the pinned commit (pedigree);
- the source archive's SHA-256 on its distribution reference.

`TestIntelMediaSBOMMatchesTheLock` fails if the file and the lock disagree. To regenerate it, run
`VELVET_UPDATE_INTEL_MEDIA_SBOM=1 go test -run TestIntelMediaSBOMMatchesTheLock ./internal/deployment/`.
The build checks that each component's pins (tag, commit, archive URL, SHA-256) and license match the lock, and the image ships the file beside the lock at
`/usr/share/velvet/intel-media-stack.cdx.json`. It is not under the license directory, because the
direct-install archive copies that directory but ships none of these libraries.

The release vulnerability gate (`scripts/deps/scan-images.sh`, `scripts/deps/trivy-scan.sh`) scans
the SBOM with `trivy sbom`, with the same rule and the same exceptions file as the server image. It
fails on a fixable HIGH or CRITICAL finding. A `--rootfs` scan reads the copy the tree ships, if any.

**Trivy matches nothing in it today.** Trivy 0.69.3 has no advisory source for `pkg:github` purls
and does no CPE matching. It reads the file and reports no vulnerability-detectable packages, so
this scan cannot fail on these components yet. It is in the gate so that the inventory travels with
the image and is scanned by a scanner that can match it. Until then, the stack's CVEs are tracked by
hand, against Intel's security advisories and the upstream releases, at each update below.

## What the image ships, per vendor

| Vendor | In the image | From the host or container runtime |
|---|---|---|
| Intel (amd64) | iHD 26.3.5 at `/opt/velvet-media/dri/iHD_drv_video.so`; gmmlib, libva (DRM) and the VPL runtime in `/opt/velvet-media/lib`; FFmpeg's own static libva and oneVPL dispatcher | the i915 or xe kernel driver and the render node (`--device`, `--group-add <render gid>`) |
| AMD | Debian trixie's `mesa-va-drivers` (radeonsi, also r600, nouveau, virtio-gpu, d3d12) with LLVM and libdrm, unchanged | amdgpu kernel driver and render node; AMF is the host's (Windows backend) |
| NVIDIA | nothing of NVIDIA's: FFmpeg's NVDEC/NVENC/CUDA support is built in from nv-codec-headers and opens the driver's libraries at run time | `libcuda`, `libnvcuvid`, `libnvidia-encode` from the host driver, injected by the NVIDIA Container Toolkit |
| ARM (arm64) | Mesa VA drivers; v4l2m2m is in FFmpeg | the kernel's V4L2 M2M devices |

Intel GPUs older than Broadwell need the i965 driver, which is not shipped, and use software, as
before. On arm64, Intel ships neither driver nor runtime, so the `intel-media-arm64` stage is empty.

### Driver search path

`LIBVA_DRIVERS_PATH=/opt/velvet-media/dri` (the image's `ENV`, unchanged) is one directory. On
amd64 it holds the source-built `iHD_drv_video.so`, plus a link for every Mesa driver into Debian's
`/usr/lib/<triplet>/dri`. Both FFmpeg's static libva and the shipped libva (whose default `driverdir`
is the same directory) look there. The image sets no `LIBVA_DRIVER_NAME`. libva picks each render
node's driver from its kernel driver (i915 or xe: iHD; amdgpu: radeonsi), so an AMD host never
loads iHD. An operator can still set `LIBVA_DRIVER_NAME` in their own override.

The built libraries carry a RUNPATH to `/opt/velvet-media/lib`, and the image's linker
configuration includes them (`/etc/ld.so.conf.d/velvet-media.conf`). FFmpeg's oneVPL dispatcher
searches only fixed system directories, so `/usr/lib/x86_64-linux-gnu/libmfx-gen.so.1.2` is a link
to the built runtime. `runtime-rootfs.sh check` fails if any of this is missing. It also fails if
Debian's `intel-media-va-driver`, `intel-media-va-driver-non-free`, `libigdgmm12`, `libva2`,
`libva-drm2` or `libmfx-gen1.2` would ship beside the built stack, or if a second iHD driver is
present.

### What the image installed before this change

Debian trixie, amd64: `intel-media-va-driver` 25.2.3+dfsg1-1 (free kernels), `libigdgmm12`
22.7.2+ds1-1, `libmfx-gen1.2` 25.1.4-1, which pulled in `libva2` and `libva-drm2` 2.22.0-3, and
`mesa-va-drivers` 25.0.7-2+deb13u1. Mesa needs no libva, and iHD needs only gmmlib and libstdc++,
so with the VPL runtime built from source no Debian libva ships at all.

## Distroless runtime

The server image already shipped on `gcr.io/distroless/cc-debian13`. This change keeps
that layout: the Debian closure check (`runtime-rootfs.sh check` runs the image's own dynamic
linker on every ELF file), CA certificates and time zones from the base, user 65532, the entrypoint,
`/opt/velvet-media/bin/ffmpeg` and `ffprobe`, the plugin bundle at `/usr/share/velvet/plugins`, and
the labels. The `demo` stage is distroless too (it is built on `runtime-base`).

Commands that need a shell, `wget`, `curl` or `apt` inside the server container: **none**. Every
server healthcheck in `apps/server/compose.yaml`, `apps/server/demo/compose.yaml` and
`deploy/compose/compose.yaml`, the image `HEALTHCHECK`, and every `exec` in
`.github/workflows/release-container.yml` and `transcode-hardware-conformance.yml` runs
`/velvet-server healthcheck http://127.0.0.1:8080/readyz`.
`scripts/runtime-image-media-tools.sh` execs only the bundled ffmpeg and ffprobe, and
`scripts/test-in-runtime-image.sh` mounts its own static busybox for the tests. The
`CMD-SHELL` healthchecks and `docker exec` calls that remain are in the Postgres and Web containers,
which are not this image.

### NVIDIA

The NVIDIA Container Toolkit, in both its legacy hook and CDI modes, bind-mounts the host driver's
libraries into the container's `/usr/lib/x86_64-linux-gnu` and refreshes the container's linker
cache with the host's `ldconfig`. Distroless does not break either step:
- The image ships `/etc/ld.so.conf` (`include /etc/ld.so.conf.d/*.conf`), which distroless leaves
  out, so a rebuilt cache keeps both the toolkit's entries and `velvet-media.conf`.
- `/usr/lib/x86_64-linux-gnu` is on Debian glibc's built-in search path, so `dlopen("libcuda.so.1")`
  and the rest resolve even if the toolkit cannot rewrite the cache, for example because the root
  filesystem is read-only.
- The source-built Intel libraries resolve through their RUNPATH and the
  `/usr/lib/x86_64-linux-gnu` link, so a cache the toolkit rewrites cannot lose them.

The toolkit needs no shell or `ldconfig` in the image. This was not run on an NVIDIA host here:
check the device page (`/api/v1/system/media-capabilities`) after deploying to one.

## Checking a GPU host

[`scripts/media/hw-smoke.sh`](../../../scripts/media/hw-smoke.sh) runs on the GPU host and takes
an image tag and two HEVC files (8-bit and 10-bit). Each check runs in a throwaway container whose
entrypoint is the bundled FFmpeg, with one render node, the render group, the files mounted
read-only, no network and no capabilities. The checks:
- `-hwaccels`;
- VAAPI initialization, printing the libva and driver lines vainfo would;
- VAAPI and QSV decodes of both files, with frames downloaded from the GPU, so a silent software
  fallback fails;
- a key-frame-only (`-skip_frame nokey`) decode.

Every run has `-xerror`, because by default FFmpeg conceals broken frames and keeps going. A driver
that returns failed or corrupt decodes without hanging is one of the failures this test is for. A
run passes only if FFmpeg exits 0, reports the end of its run through `-progress`, and decoded at
least one frame. Each decode reads the first `--seconds` (default 20) of the file, key-frame runs
included, so a long file stays inside the hang limit.

It prints PASS or FAIL per check (with the frame count) and the iHD driver version, and it times out
a hung decode.

```sh
scripts/media/hw-smoke.sh --device /dev/dri/renderD128 velvet-server:<tag> hevc-8bit.mkv hevc-10bit.mkv
```

## Updating

Version bumps are manual. No Renovate rule tracks these tags yet: a follow-up will add one, with a
post-upgrade step that records each new archive's SHA-256.

Take one Intel quarterly release at a time: media-driver's release notes name the gmmlib and libva
it was built against, and vpl-gpu-rt's name the driver. For each one:
1. Update the lock (version, tag, commit, URL, archive SHA-256, license files with their SHA-256).
2. Update the `ADD --checksum` lines in `intel-media-sources`.
3. Regenerate the SBOM (above).
4. Update the driver version `runtime-check` greps for, and this document's table.
5. Check the new driver still exports a `__vaDriverInit_1_<minor>` at or below FFmpeg's libva
   (`ffmpeg_va_minor` in `runtime-check`; the build fails otherwise).
6. Check Intel's security advisories for the components.
7. Run `go test ./internal/deployment/` and an amd64 image build, then `hw-smoke.sh` on an Intel host.

The build compiles the driver from source, which adds most of the image's amd64 build time. BuildKit
caches the stage until the lock, the script or the Debian base changes.
