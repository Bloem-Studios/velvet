# syntax=docker/dockerfile:1.7.1@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e

# Debian, as every stage that builds or runs our code is. CGO_ENABLED=0 keeps
# the binaries static, so the runtime stage needs no Go libraries.
FROM golang:1.27.3-trixie@sha256:af1bfc2614ebb1dbd31af514b78740fd678850e76498762b425ecee4c5c6ea80 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILT_AT=unknown
ARG PACKAGE_TYPE=container
ARG SBOM_EVIDENCE=unavailable
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/Velvet-Project/velvet-server/internal/buildinfo.Version=${VERSION} -X github.com/Velvet-Project/velvet-server/internal/buildinfo.Commit=${COMMIT} -X github.com/Velvet-Project/velvet-server/internal/buildinfo.BuiltAt=${BUILT_AT} -X github.com/Velvet-Project/velvet-server/internal/buildinfo.PackageType=${PACKAGE_TYPE} -X github.com/Velvet-Project/velvet-server/internal/buildinfo.SBOMEvidence=${SBOM_EVIDENCE}" \
    -o /out/velvet-server ./cmd/velvet-server
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
    -o /out/velvet-demo-bootstrap ./cmd/velvet-demo-bootstrap
# The performer identity backfill's maintenance tool, run with Core stopped
# (docs/operations/performer-identity-backfill.md).
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
    -o /out/velvet-performer-identity ./cmd/velvet-performer-identity
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
    -o /out/velvet-scene-match-transfer ./cmd/velvet-scene-match-transfer
RUN mkdir /data

# A velvet-plugins checkout, passed with
#   --build-context velvet-plugins=<checkout>
# Without it this stage is empty and the image ships bundled-plugins/ as the
# build context holds it.
FROM scratch AS velvet-plugins

# Builds the bundled plugins (scripts/bundle-plugins.mjs) from the
# velvet-plugins checkout when one was passed.
#
# The upgrade migration moves TMDB and stash-box providers onto these
# plugins, so the production image refuses to build without both of them.
# Only a development or conformance build that is never released may opt out
# with
#   --build-arg BUNDLED_PLUGINS=optional
# and its migrated providers then report their plugin as not installed.
# The bundler builds the Go plugins and runs on Node: Debian's Go image, with
# Debian's nodejs and npm when there are plugins to build.
FROM golang:1.27.3-trixie@sha256:af1bfc2614ebb1dbd31af514b78740fd678850e76498762b425ecee4c5c6ea80 AS plugins-bundle

WORKDIR /src
COPY scripts/bundle-plugins.mjs scripts/bundle-plugins.mjs
COPY bundled-plugins/ bundled-plugins/
COPY --from=velvet-plugins / /velvet-plugins/
ARG BUILT_AT=unknown
ARG BUNDLED_PLUGINS=required
RUN if [ -f /velvet-plugins/package.json ]; then \
      apt-get update && apt-get install -y --no-install-recommends nodejs npm && \
      rm -rf /var/lib/apt/lists/* && \
      npm --prefix /velvet-plugins ci --ignore-scripts --no-audit --no-fund && \
      released_at=$(case "$BUILT_AT" in [0-9][0-9][0-9][0-9]-*) echo "$BUILT_AT";; *) date -u +%Y-%m-%dT%H:%M:%SZ;; esac) && \
      node scripts/bundle-plugins.mjs /velvet-plugins --released-at "$released_at" && \
      test -f bundled-plugins/index.json; \
    fi && \
    case "$BUNDLED_PLUGINS" in \
      optional) ;; \
      required) \
        for plugin in '"app.velvet.metadata.tmdb"' '"app.velvet.metadata.stashbox"' '"app.velvet.metadata.timestamp-trade"' '"app.velvet.metadata.babepedia"' '"app.velvet.metadata.boobpedia"'; do \
          grep -qF "$plugin" bundled-plugins/index.json 2>/dev/null || { \
            echo "The production image must bundle the first-party plugins but $plugin is missing." >&2; \
            echo "Pass --build-context velvet-plugins=<velvet-plugins checkout>, or --build-arg BUNDLED_PLUGINS=optional for a build that is never released." >&2; \
            exit 1; }; \
        done ;; \
      *) echo "BUNDLED_PLUGINS must be required or optional" >&2; exit 1 ;; \
    esac

# FFmpeg is not compiled here. The media runtime is BtbN FFmpeg-Builds' static
# linux64-gpl / linuxarm64-gpl build of upstream FFmpeg's release/8.1 branch, unpatched and
# without nonfree parts, pinned by its month-end release tag and SHA-256 and recorded in
# internal/buildinfo/ffmpeg.lock.json. Only glibc and libgcc are loaded with it; GPU runtimes are
# opened at run time (see runtime-base).
FROM scratch AS media-download-amd64
ADD --checksum=sha256:41e9c565594c390622cf968d82fa4135d9e9a11d06c1515644288cbc844e3380 \
    https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2026-10-31-12-59/ffmpeg-n8.1.3-27-g8dca1586f4-linux64-gpl-8.1.tar.xz \
    /ffmpeg.tar.xz

FROM scratch AS media-download-arm64
ADD --checksum=sha256:a08c0ee6e1c4e02139344b303002dcc7c37cf125d639f1fbd15dabee40fcb525 \
    https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2026-10-31-12-59/ffmpeg-n8.1.3-27-g8dca1586f4-linuxarm64-gpl-8.1.tar.xz \
    /ffmpeg.tar.xz

# BuildKit sets TARGETARCH in the global scope to the platform being built. Don't redeclare it
# before the first FROM: under this frontend a bare global ARG TARGETARCH empties it here.
FROM media-download-${TARGETARCH} AS media-download

# Unpacks the verified archive; ffplay, documentation and presets are not shipped.
# The extracted binaries are checked against the lock too, not only the archive.
# Debian like every other stage; xz-utils is installed for tar -J here only (the stage ships
# nothing but the checked binaries, so the tool's version cannot change what is shipped).
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS media
ARG TARGETARCH
COPY --from=media-download /ffmpeg.tar.xz /tmp/ffmpeg.tar.xz
RUN apt-get update && apt-get install -y --no-install-recommends xz-utils && \
    rm -rf /var/lib/apt/lists/* && \
    mkdir -p /tmp/ffmpeg /opt/velvet-media/bin /out/licenses && \
    tar -xJf /tmp/ffmpeg.tar.xz -C /tmp/ffmpeg --strip-components=1 && \
    case "$TARGETARCH" in \
      amd64) ffmpeg_sha=6ad8e7b802374502e927fdcf6de8019f4f24cac3c80fbfe3b41eda6f08648b55; ffprobe_sha=8c638116ac7d084ad516656e8e2541c888339a93538b8759ddcd4d766aad1601 ;; \
      arm64) ffmpeg_sha=81055f3832d40695f98af62842459e67ec52d638a402ef133fdc726f5690d89e; ffprobe_sha=cdf7721f7a2b8cdd8b783f18d367c26d484b38e2aeaa2ac99942a77b0592ca1b ;; \
      *) echo "no pinned FFmpeg for $TARGETARCH" >&2; exit 1 ;; \
    esac && \
    printf '%s  %s\n%s  %s\n' "$ffmpeg_sha" /tmp/ffmpeg/bin/ffmpeg "$ffprobe_sha" /tmp/ffmpeg/bin/ffprobe | sha256sum -c - && \
    install -m 0755 /tmp/ffmpeg/bin/ffmpeg /tmp/ffmpeg/bin/ffprobe /opt/velvet-media/bin/ && \
    cp /tmp/ffmpeg/LICENSE.txt /out/licenses/FFmpeg-COPYING.GPLv3 && \
    rm -rf /tmp/ffmpeg /tmp/ffmpeg.tar.xz

# The license texts and copyright notices of FFmpeg and of every library its build links,
# vendored by scripts/vendor-ffmpeg-licenses.mjs at the revisions ffmpeg.lock.json pins
# and recorded in media/ffmpeg-licenses.lock.json. The build fails closed: every file must match
# its recorded SHA-256 and no unrecorded file may be present. Installed read-only.
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS ffmpeg-licenses
COPY media/licenses /tmp/ffmpeg-licenses
RUN cd /tmp/ffmpeg-licenses && \
    sha256sum --check --strict --quiet SHA256SUMS && \
    test "$(find . -type f ! -name SHA256SUMS | wc -l)" -eq "$(wc -l < SHA256SUMS)" && \
    rm SHA256SUMS && \
    mkdir -p /out && cp -R /tmp/ffmpeg-licenses /out/ffmpeg && \
    find /out/ffmpeg -type d -exec chmod 0555 {} + && \
    find /out/ffmpeg -type f -exec chmod 0444 {} +

# Intel's media stack, built from pinned upstream source rather than taken from Debian:
# gmmlib, libva, the iHD driver in its free-kernel build and the VPL GPU runtime, one Intel quarterly
# release, as media/intel-media-stack.lock.json records (docs/intel-media-stack.md). Every archive is
# pinned by its SHA-256 here; nothing is mirrored, the upstream URLs are the source. amd64 only: Intel
# ships the driver and runtime for x86-64 alone, so arm64 gets an empty tree.
FROM scratch AS intel-media-sources
ADD --checksum=sha256:94d0038ef92bb65b86d08f004197c56f8d81f82f9ac7a25c202a88afd653a30b \
    https://github.com/intel/gmmlib/archive/refs/tags/intel-gmmlib-22.10.2.tar.gz /gmmlib.tar.gz
ADD --checksum=sha256:eec6050b52876f229bd35e9df17cd31a06785e18e6f7990c445b584628483d67 \
    https://github.com/intel/libva/releases/download/2.24.1/libva-2.24.1.tar.bz2 /libva.tar.bz2
ADD --checksum=sha256:76f41c06cefc91d57e0b7d366b7a91b8420ec77939326491795f9fb26afca7e7 \
    https://github.com/intel/media-driver/archive/refs/tags/intel-media-26.3.5.tar.gz /media-driver.tar.gz
ADD --checksum=sha256:92867a0f8c09d81419102a61713e9f98dfd2af3fc9c91c6f4fb6d0c784c8e442 \
    https://github.com/intel/vpl-gpu-rt/archive/refs/tags/intel-onevpl-26.3.5.tar.gz /vpl-gpu-rt.tar.gz

# scripts/build-intel-media.sh builds the four into /opt/velvet-media with Debian's hardening flags,
# checks each license file and the SBOM against the lock, and fails unless the hardening took effect
# (fortify, stack protector, full RELRO) and the driver was configured without its non-free kernels.
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS intel-media-amd64
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential cmake ninja-build meson pkgconf python3 libdrm-dev bzip2 && \
    rm -rf /var/lib/apt/lists/*
COPY --from=intel-media-sources / /tmp/intel-media-sources/
COPY media/intel-media-stack.lock.json /tmp/intel-media-stack.lock.json
COPY media/intel-media-stack.cdx.json /tmp/intel-media-stack.cdx.json
COPY scripts/build-intel-media.sh /usr/local/bin/build-intel-media
RUN build-intel-media /tmp/intel-media-stack.lock.json /tmp/intel-media-stack.cdx.json /tmp/intel-media-sources /out

FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS intel-media-arm64
RUN mkdir /out

FROM intel-media-${TARGETARCH} AS intel-media

# The shipped image is distroless: Debian 13's glibc, libgcc, libstdc++, OpenSSL, CA certificates
# and time zones, a nonroot user (65532), and no shell, package manager or coreutils. Pinned by its
# multi-architecture index digest.
FROM gcr.io/distroless/cc-debian13@sha256:e8343d4a7da8bb210df0c3ea29de38bbadbba6c773bed0cd8bde506fca3a5c44 AS runtime-os

# The GPU runtimes the packaged FFmpeg opens when a device is present, with their whole
# shared-library closure (scripts/runtime-rootfs.sh collect). FFmpeg links only glibc and libgcc,
# which the base ships; the runtimes are:
#   - mesa-va-drivers, from Debian trixie: VAAPI for AMD (radeonsi), plus nouveau and virtio-gpu;
#   - on amd64, the Intel stack the intel-media stage built: the iHD driver for VAAPI
#     on Broadwell and newer, and the VPL GPU runtime for QSV on Tiger Lake and newer (Broadwell to
#     Ice Lake use VAAPI through iHD). Its tree is copied here so its libraries' Debian closure
#     (libdrm) is collected too.
# Intel GPUs older than Broadwell need i965-va-driver, which is not installed: they use software.
# The upgrade brings the copied GPU packages to Debian's current fixes. The distroless base's own
# packages (glibc, OpenSSL, the CA bundle, tzdata) change only when its pinned digest is bumped, so a
# release bumps both base digests (docs/deployment.md). Every copied package and
# version is recorded in /usr/share/velvet/runtime-packages.txt, its copyright notice in
# /usr/share/doc/<package>/copyright and its dpkg record in /var/lib/dpkg/status.d/, so an image
# can be traced to the GPU userspace it ships and scanned like the base's own packages. nice and
# ionice come alone, for idle-priority pHash frame grabs.
# NVIDIA's libcuda, libnvcuvid and libnvidia-encode come from the host's driver through the NVIDIA
# container toolkit, AMD's AMF runtime from the host as well: neither is shipped here.
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS runtime-libraries
ARG TARGETARCH
COPY --from=runtime-os /var/lib/dpkg/status.d /tmp/base-status.d
COPY --from=intel-media /out/ /
COPY scripts/runtime-rootfs.sh /usr/local/bin/runtime-rootfs
RUN runtime-rootfs collect /tmp/base-status.d /out

# The image's root filesystem, before its closure is checked.
FROM runtime-os AS runtime-rootfs
COPY --from=runtime-libraries /out/ /
COPY --from=intel-media /out/ /
COPY --from=media /opt/velvet-media/bin /opt/velvet-media/bin
COPY --from=media /out/licenses /usr/share/licenses/velvet-server
# /out holds only ffmpeg/, so the directory keeps its read-only mode.
COPY --from=ffmpeg-licenses /out/ /usr/share/licenses/velvet-server/
COPY internal/buildinfo/ffmpeg.lock.json /usr/share/velvet/ffmpeg.lock.json
COPY media/NOTICE.md /usr/share/licenses/velvet-server/NOTICE.md
COPY LICENSE /usr/share/licenses/velvet-server/AGPL-3.0-only.txt
COPY LICENSING.md /usr/share/licenses/velvet-server/LICENSING.md
COPY --from=build /out/velvet-server /velvet-server
COPY --from=build /out/velvet-performer-identity /velvet-performer-identity
COPY --from=build /out/velvet-scene-match-transfer /velvet-scene-match-transfer
COPY --chown=65532:65532 --from=build /data /data

# Checks the root filesystem from outside, since it has no shell: Debian holds it at /rootfs and runs
# its binaries in a chroot. scripts/runtime-rootfs.sh check builds the linker cache the image ships,
# runs the image's own dynamic linker on every ELF file in it (failing on any library or symbol
# version it cannot find) and fails on a shell, apt or dpkg, or a package without its notice.
FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f AS runtime-check
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends binutils jq && rm -rf /var/lib/apt/lists/*
COPY --from=runtime-rootfs / /rootfs
COPY scripts/runtime-rootfs.sh /usr/local/bin/runtime-rootfs
RUN runtime-rootfs check /rootfs /out && \
    for tool in ffmpeg ffprobe; do \
      printf '#!/bin/sh\nexec chroot --userspec=65532:65532 /rootfs /opt/velvet-media/bin/%s "$@"\n' "$tool" > "/usr/local/bin/$tool" && \
      chmod 0755 "/usr/local/bin/$tool"; \
    done && \
    chroot --userspec=65532:65532 /rootfs /usr/bin/nice -n 19 /usr/bin/ionice -c 3 -t /opt/velvet-media/bin/ffmpeg -hide_banner -version | \
      grep -q '^ffmpeg version '
# The source-built Intel stack on amd64: the iHD driver is the pinned release and
# exports an entry point FFmpeg's libva can call, and the VPL runtime exports the oneVPL one.
# FFmpeg links libva statically (ffmpeg.lock.json, libva f052e984: VA-API 1.25), and that loader
# looks up __vaDriverInit_1_<minor> from its own minor down to 1_0, so the driver must export one
# with a minor at or below it. ffmpeg_va_minor is that minor: raise it with the FFmpeg bump that
# brings a newer libva, never to suit a driver.
RUN if [ "${TARGETARCH}" = amd64 ]; then \
      ffmpeg_va_minor=25 && \
      ihd=/rootfs/opt/velvet-media/dri/iHD_drv_video.so && \
      strings -a "$ihd" | grep -q -F 'Intel iHD driver for Intel(R) Gen Graphics - 26.3.5' && \
      minors=$(readelf --dyn-syms --wide "$ihd" | sed -n -E 's/.* __vaDriverInit_1_([0-9]+)(@.*)?$/\1/p') && \
      usable= && \
      for minor in $minors; do if [ "$minor" -le "$ffmpeg_va_minor" ]; then usable=$minor; fi; done && \
      { [ -n "$usable" ] || { echo "iHD exports __vaDriverInit_1_{$(echo $minors)}, none at or below FFmpeg's libva 1.$ffmpeg_va_minor" >&2; exit 1; }; } && \
      readelf --dyn-syms --wide /rootfs/opt/velvet-media/lib/libmfx-gen.so.1.2 | grep -q -E ' MFXInitialize(@|$)'; \
    fi
# The packaged media runtime's contract, checked on the image it ships in (its FFmpeg, in a chroot
# of its root filesystem, as its user): the pinned version,
# GPL without anything on upstream FFmpeg's nonfree list (the lock's nonfreeCheck.absent), every
# codec, filter and hardware path Velvet uses, and an x264 encode read back by ffprobe. Each listing
# is kept in a file and must exit 0, so an ffmpeg that fails cannot pass an absence check. Every
# absent entry is looked for in every listing in both its hyphen and underscore spellings; the
# pattern after it also catches the names those libraries give their codecs and filters (scale_npp).
RUN ffmpeg=/usr/local/bin/ffmpeg && \
    "$ffmpeg" -hide_banner -version > /tmp/ffmpeg-version && \
    "$ffmpeg" -hide_banner -buildconf > /tmp/ffmpeg-buildconf && \
    "$ffmpeg" -hide_banner -encoders > /tmp/ffmpeg-encoders && \
    "$ffmpeg" -hide_banner -decoders > /tmp/ffmpeg-decoders && \
    "$ffmpeg" -hide_banner -filters > /tmp/ffmpeg-filters && \
    "$ffmpeg" -hide_banner -hwaccels > /tmp/ffmpeg-hwaccels && \
    "$ffmpeg" -hide_banner -devices > /tmp/ffmpeg-devices && \
    grep -q '^ffmpeg version n8.1.3-27-g8dca1586f4' /tmp/ffmpeg-version && \
    grep -q -- '--enable-gpl' /tmp/ffmpeg-buildconf && \
    grep -q -- '--disable-libfdk-aac' /tmp/ffmpeg-buildconf && \
    for flag in --enable-nonfree --enable-libfdk-aac --enable-decklink --enable-libtls --enable-libnpp --enable-cuda-nvcc; do \
      ! grep -q -- "${flag}" /tmp/ffmpeg-buildconf || exit 1; \
    done && \
    for name in libfdk_aac libfdk-aac decklink libtls libnpp cuda-nvcc cuda_nvcc; do \
      ! grep -q -i -F -- "${name}" /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders /tmp/ffmpeg-filters /tmp/ffmpeg-devices /tmp/ffmpeg-hwaccels || exit 1; \
    done && \
    ! grep -q -i -E 'fdk|decklink|libtls|_npp|cuda_nvcc' /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders /tmp/ffmpeg-filters /tmp/ffmpeg-devices && \
    ! grep -q 'libfdk_aac' /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders && \
    grep -q ' png ' /tmp/ffmpeg-decoders && \
    grep -q ' libdav1d ' /tmp/ffmpeg-decoders && \
    grep -q ' mjpeg ' /tmp/ffmpeg-encoders && \
    grep -q ' libx264 ' /tmp/ffmpeg-encoders && \
    case "${TARGETARCH}" in \
      amd64) hwaccels="vaapi qsv cuda"; encoders="h264_vaapi h264_qsv h264_nvenc"; gpufilters="vpp_qsv scale_qsv" ;; \
      *) hwaccels="vaapi cuda"; encoders="h264_vaapi h264_nvenc h264_v4l2m2m"; gpufilters="" ;; \
    esac && \
    for filter in alimiter pan aformat scale zscale tonemap hwupload hwdownload scale_vaapi scale_cuda ${gpufilters}; do \
      grep -q " ${filter} " /tmp/ffmpeg-filters || exit 1; \
    done && \
    for hwaccel in ${hwaccels}; do \
      grep -qx "${hwaccel}" /tmp/ffmpeg-hwaccels || exit 1; \
    done && \
    for encoder in ${encoders}; do \
      grep -q " ${encoder} " /tmp/ffmpeg-encoders || exit 1; \
    done && \
    rm /tmp/ffmpeg-version /tmp/ffmpeg-buildconf /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders \
      /tmp/ffmpeg-filters /tmp/ffmpeg-hwaccels /tmp/ffmpeg-devices && \
    "$ffmpeg" -hide_banner -v error -f lavfi -i color=c=black:s=32x32:r=1:d=1 \
      -c:v libx264 -pix_fmt yuv420p -f mp4 /tmp/encoder-smoke.mp4 && \
    /usr/local/bin/ffprobe -v error -select_streams v:0 -show_entries stream=codec_name \
      -of default=nw=1:nk=1 /tmp/encoder-smoke.mp4 | grep -qx h264 && \
    rm /rootfs/tmp/encoder-smoke.mp4

# The checked root filesystem with the linker cache the check built and its closure report. Copying
# the check's output makes every build of this stage run the checks above.
FROM runtime-rootfs AS runtime-base
COPY --from=runtime-check /out/ /

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILT_AT=unknown
LABEL org.opencontainers.image.title="Velvet Server" \
      org.opencontainers.image.description="Self-hosted Velvet media server" \
      org.opencontainers.image.source="https://github.com/Velvet-Project/velvet" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILT_AT}" \
      org.opencontainers.image.licenses="AGPL-3.0-only AND GPL-3.0-or-later"

USER 65532:65532
ENV VELVET_HTTP_ADDR=:8080 \
    VELVET_DATABASE_DRIVER=postgres \
    VELVET_DATABASE_DSN="host=postgres port=5432 user=velvet dbname=velvet sslmode=disable" \
    VELVET_FFPROBE_PATH=/opt/velvet-media/bin/ffprobe \
    VELVET_FFMPEG_PATH=/opt/velvet-media/bin/ffmpeg \
    LIBVA_DRIVERS_PATH=/opt/velvet-media/dri \
    VELVET_GENERATED_ASSET_DIR=/data/generated \
    VELVET_EXTENSION_DIR=/data/extensions \
    VELVET_BACKUP_DIR=/data/backups \
    VELVET_MANAGED_MEDIA_ROOT=/data/velvet \
    VELVET_RUNTIME_DIR=/tmp \
    VELVET_GENERATED_ASSET_TIMEOUT=30s \
    VELVET_GENERATED_TRANSCODE_TIMEOUT=6h
EXPOSE 8080
VOLUME ["/data"]
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=5 \
  CMD ["/velvet-server", "healthcheck", "http://127.0.0.1:8080/readyz"]

FROM runtime-base AS demo

LABEL org.opencontainers.image.description="Isolated Velvet public demo server" \
      org.velvet-project.deployment-mode="demo" \
      org.velvet-project.telemetry-policy="disabled" \
      org.velvet-project.distribution-policy="local-conformance-only"
COPY --from=build /out/velvet-demo-bootstrap /velvet-demo-bootstrap
COPY demo/corpus/manifest.json /usr/share/velvet/demo/manifest.json
ENV VELVET_DEPLOYMENT_MODE=demo \
    VELVET_DEMO_DATA_ROOT=/data \
    VELVET_DATABASE_DRIVER=postgres \
    VELVET_DATABASE_DSN="host=/data/instance/postgres dbname=velvet_demo user=velvet_demo sslmode=disable" \
    VELVET_DEMO_CORPUS_MANIFEST=/usr/share/velvet/demo/manifest.json \
    VELVET_DEMO_CORPUS_ROOT=/media/demo
ENTRYPOINT ["/velvet-demo-bootstrap"]
CMD ["serve"]

FROM runtime-base AS production

LABEL org.velvet-project.deployment-mode="production" \
      org.velvet-project.distribution-policy="signed-release"
# Plugins built by scripts/bundle-plugins.mjs in the plugins-bundle stage,
# which fails unless the bundle carries both first-party metadata plugins or
# the build opted out (then without an index.json the server offers no
# bundled source).
COPY --from=plugins-bundle /src/bundled-plugins/ /usr/share/velvet/plugins/
ENV VELVET_BUNDLED_PLUGINS_DIR=/usr/share/velvet/plugins
ENTRYPOINT ["/velvet-server"]
