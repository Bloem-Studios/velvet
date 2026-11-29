# Bloem server image: the published upstream image with only the three Go binaries replaced.
# BUILD_IMAGE is upstream's own compile stage (docker build --target build apps/server).
ARG BUILD_IMAGE
ARG UPSTREAM_SERVER_IMAGE

FROM ${BUILD_IMAGE} AS build

FROM ${UPSTREAM_SERVER_IMAGE}
ARG COMMIT
ARG UPSTREAM_TAG=v0.1.0-beta.1
# Same paths and ownership as upstream's apps/server/Dockerfile (plain COPY, no --chown).
COPY --from=build /out/velvet-server /velvet-server
COPY --from=build /out/velvet-performer-identity /velvet-performer-identity
COPY --from=build /out/velvet-scene-match-transfer /velvet-scene-match-transfer
LABEL org.opencontainers.image.revision=${COMMIT} \
      org.opencontainers.image.source=https://github.com/Bloem-Studios/velvet \
      org.bloem-studios.upstream-release=${UPSTREAM_TAG}
