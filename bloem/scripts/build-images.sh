#!/bin/sh
# Usage: build-images.sh [--save <dir>]
# Builds bloem/velvet-server:<sha12> and bloem/velvet-web:<sha12> for HEAD of the
# repository you run it in, checks both, and optionally saves them to a tar.
# Last line of output: server=bloem/velvet-server:<sha12> web=bloem/velvet-web:<sha12>
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck disable=SC1091
. "$here/../upstream-release.env"

die() { echo "build-images: $*" >&2; exit 1; }

save_dir=
while [ $# -gt 0 ]; do
  case $1 in
    --save) [ $# -ge 2 ] || { echo "usage: build-images.sh [--save <dir>]" >&2; exit 2; }
            save_dir=$2; shift 2 ;;
    *) echo "usage: build-images.sh [--save <dir>]" >&2; exit 2 ;;
  esac
done

root=$(git rev-parse --show-toplevel) || die "not inside a git repository"
cd "$root"

# 1. Dirty tree: tracked modifications and untracked files not covered by .gitignore.
[ -z "$(git status --porcelain)" ] || die "uncommitted changes; commit or stash them first, so the images match a commit"

# 2. Stale upstream release.
newest=$(git describe --tags --abbrev=0 --match 'v*')
[ "$newest" = "$UPSTREAM_TAG" ] ||
  die "upstream-release.env says $UPSTREAM_TAG but the branch contains $newest; bump bloem/upstream-release.env (and its image digests) to $newest"

# 3. Web dependencies: the overlay keeps upstream's node_modules.
git diff --quiet "$UPSTREAM_TAG" -- apps/web/package.json apps/web/package-lock.json apps/web/patches ||
  die "web dependencies changed since $UPSTREAM_TAG; the overlay would ship the old node_modules. Bump the upstream release or build the web image fully"

# 4. Schema.
git diff --quiet "$UPSTREAM_TAG" -- apps/server/internal/storage/migrations_registry.go ||
  die "schema changed since $UPSTREAM_TAG; Phase 1 images must not change the database schema"

commit=$(git rev-parse HEAD)
sha12=$(git rev-parse --short=12 HEAD)
version="$UPSTREAM_TAG+bloem.$sha12"
server_image="bloem/velvet-server:$sha12"
web_image="bloem/velvet-web:$sha12"
build_image="bloem/velvet-server-build:$sha12"
builder_image="bloem/velvet-web-builder:$sha12"

# Every Dockerfile build arg must be non-empty before any docker build.
for pair in "COMMIT=$commit" "UPSTREAM_TAG=$UPSTREAM_TAG" "UPSTREAM_SERVER_IMAGE=${UPSTREAM_SERVER_IMAGE:-}" \
            "UPSTREAM_WEB_IMAGE=${UPSTREAM_WEB_IMAGE:-}" "BUILD_IMAGE=$build_image" "BUILDER_IMAGE=$builder_image" \
            "sha12=$sha12"; do
  [ -n "${pair#*=}" ] || die "${pair%%=*} is empty (check bloem/upstream-release.env)"
done

# Server: compile stage from upstream's Dockerfile, then overlay on the released image.
docker build --target build --build-arg "VERSION=$version" --build-arg "COMMIT=$commit" \
  -t "$build_image" apps/server
docker build -f bloem/docker/server.Dockerfile \
  --build-arg "BUILD_IMAGE=$build_image" \
  --build-arg "UPSTREAM_SERVER_IMAGE=$UPSTREAM_SERVER_IMAGE" \
  --build-arg "COMMIT=$commit" --build-arg "UPSTREAM_TAG=$UPSTREAM_TAG" \
  -t "$server_image" bloem/docker

# Web.
docker build --target builder --build-arg "VERSION=$version" --build-arg "COMMIT=$commit" \
  -t "$builder_image" apps/web
docker build -f bloem/docker/web.Dockerfile \
  --build-arg "BUILDER_IMAGE=$builder_image" \
  --build-arg "UPSTREAM_WEB_IMAGE=$UPSTREAM_WEB_IMAGE" \
  --build-arg "COMMIT=$commit" --build-arg "UPSTREAM_TAG=$UPSTREAM_TAG" \
  -t "$web_image" bloem/docker

sh "$here/check-image.sh" server "$server_image" "$commit"
sh "$here/check-image.sh" web "$web_image" "$commit"

if [ -n "$save_dir" ]; then
  mkdir -p "$save_dir"
  tar_name="velvet-images-$sha12.tar"
  docker save -o "$save_dir/$tar_name" "$server_image" "$web_image"
  (cd "$save_dir" && sha256sum "$tar_name" >"$tar_name.sha256")
fi

echo "server=$server_image web=$web_image"
