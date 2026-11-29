# Bloem web image: the published upstream image with only Velvet's own web code replaced.
# BUILDER_IMAGE is upstream's own compile stage (docker build --target builder apps/web).
# node_modules, /plugins, /usr/local/bin and /app/data stay as upstream shipped them.
ARG BUILDER_IMAGE
ARG UPSTREAM_WEB_IMAGE

FROM ${BUILDER_IMAGE} AS builder

FROM ${UPSTREAM_WEB_IMAGE}
ARG COMMIT
ARG UPSTREAM_TAG
# Same paths and ownership as upstream's apps/web/Dockerfile production stage.
COPY --from=builder --chown=1000:1000 /app/dist /app/dist
COPY --from=builder --chown=1000:1000 /app/src /app/src
COPY --from=builder --chown=1000:1000 /app/package.json /app/package.json
COPY --from=builder --chown=1000:1000 /app/scripts/plugin-startup.mjs /app/scripts/plugin-startup.mjs
COPY --from=builder --chown=1000:1000 /app/scripts/start-server.mjs /app/scripts/start-server.mjs
LABEL org.opencontainers.image.revision=${COMMIT} \
      org.opencontainers.image.source=https://github.com/Bloem-Studios/velvet \
      org.bloem-studios.upstream-release=${UPSTREAM_TAG}
