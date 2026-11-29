#!/bin/sh
# Usage: smoke.sh <server-image> <web-image>
# Runs Velvet's disposable fixture smoke (run-smoke.sh in deploy/rc, or deploy/compose after
# upstream's rename) against our images, on synthetic media made with the upstream image's own
# FFmpeg. Needs docker (with compose), go and node on PATH. Exit 0 ends with upstream's success
# line.
#
# It leaves the repository as it found it: a .env it had to create (throwaway secrets) and the
# release.env it writes, both in the stack directory, are removed on exit. An existing .env is
# used as it is and never changed; an existing release.env stops it (move it aside first).
set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH='' cd -- "$here/../.." && pwd)
# shellcheck disable=SC1091
. "$here/../upstream-release.env"

die() { echo "smoke: $*" >&2; exit 1; }

[ $# -eq 2 ] || { echo "usage: smoke.sh <server-image> <web-image>" >&2; exit 2; }
server_image=$1
web_image=$2
# Upstream main renames deploy/rc to deploy/compose; take whichever this checkout has.
rc="$root/deploy/compose"
[ -f "$rc/run-smoke.sh" ] || rc="$root/deploy/rc"
[ -f "$rc/run-smoke.sh" ] || die "no run-smoke.sh in deploy/compose or deploy/rc"

for tool in docker go node; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done
[ ! -e "$rc/release.env" ] || die "$rc/release.env already exists; move it aside, smoke.sh writes its own"

label() { docker image inspect --format '{{ index .Config.Labels "org.opencontainers.image.revision" }}' "$1"; }
server_revision=$(label "$server_image") || die "no image $server_image"
web_revision=$(label "$web_image") || die "no image $web_image"
if [ -z "$server_revision" ] || [ "$server_revision" != "$web_revision" ]; then
  die "revision labels differ or are empty: server '$server_revision', web '$web_revision'"
fi

# The service images compose.yaml pins by default; preflight checks their repository digests.
pinned() { sed -n "s/.*\${$1:-\([^}]*\)}.*/\1/p" "$rc/compose.yaml" | head -n 1; }
postgres_image=$(pinned VELVET_POSTGRES_IMAGE)
valkey_image=$(pinned VELVET_VALKEY_IMAGE)
init_image=$(pinned VELVET_INIT_IMAGE)
for image in "$postgres_image" "$valkey_image" "$init_image"; do
  case $image in *@sha256:*) ;; *) die "could not read a pinned image from compose.yaml (got '$image')" ;; esac
  docker image inspect "$image" >/dev/null 2>&1 || docker pull -q "$image" >/dev/null
done

# The Compose projects this run may have started: run-smoke.sh names its project
# velvet-smoke-<its pid>, and its pid is recorded in $work/run-smoke.pid when it starts. Also any
# container from this stack directory with such a project name. Both container filters matter:
# the working directory alone would also match a real stack run from deploy/rc.
smoke_projects() {
  {
    pid=$(cat "$work/run-smoke.pid" 2>/dev/null || true)
    [ -z "$pid" ] || echo "velvet-smoke-$pid"
    docker ps -a --filter "label=com.docker.compose.project.working_dir=$rc" \
      --format '{{ .Label "com.docker.compose.project" }}' 2>/dev/null || true
  } | grep '^velvet-smoke-[0-9][0-9]*$' | sort -u
}

# On an interrupt, test-postgres.sh kills run-smoke.sh and exits without waiting for it, so we
# get here while the fixture stack may still be up. run-smoke.sh's own trap waits for its current
# docker command, and its `compose down` would then fail on the env files removed below. So
# remove the stack's containers here (which also ends that docker command), wait until
# run-smoke.sh (its pid is in the project name) has exited and no container is left, then remove
# the projects' networks and volumes.
remove_smoke_stack() {
  projects=$(smoke_projects)
  [ -n "$projects" ] || return 0
  tries=0
  while :; do
    left=false
    for project in $projects; do
      ids=$(docker ps -aq --filter "label=com.docker.compose.project=$project")
      [ -z "$ids" ] || { left=true; echo "$ids" | xargs docker rm -f >/dev/null 2>&1 || true; }
      ! kill -0 "${project#velvet-smoke-}" 2>/dev/null || left=true
    done
    [ "$left" = true ] || break
    tries=$((tries + 1))
    [ "$tries" -lt 60 ] || { echo "smoke: run-smoke.sh or its containers still there after 60 s" >&2; break; }
    sleep 1
  done
  for project in $projects; do
    docker network ls -q --filter "label=com.docker.compose.project=$project" | xargs -r docker network rm >/dev/null 2>&1 || true
    docker volume ls -q --filter "label=com.docker.compose.project=$project" | xargs -r docker volume rm >/dev/null 2>&1 || true
  done
}

created_env=false
work=$(mktemp -d "${TMPDIR:-/tmp}/bloem-smoke.XXXXXX")
cleanup() {
  status=$?
  trap '' INT TERM
  remove_smoke_stack
  rm -f "$rc/release.env"
  [ "$created_env" = false ] || rm -f "$rc/.env"
  # PostgreSQL and Valkey leave files the host user cannot delete; remove them as root in a container.
  docker run --rm --network none -v "$work:/work" "$init_image" sh -c 'rm -rf /work/* /work/.[!.]*' >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir "$work/media" "$work/data" "$work/tmp"
media="$work/media"

# One 10-second synthetic video (testsrc2 + sine, H.264/AAC, 1280x720), made by the upstream
# image's own FFmpeg. Only one: smoke.mjs waits for every generated asset to be ready, and the
# default preview policy (trickle, 6 an hour) starts one backlog preview and one sprite at once,
# then one per 10 minutes. A second video's preview and sprite stay queued past smoke.mjs's
# 3-minute deadline, with the published upstream images too (tried 2026-11-29).
docker run --rm --network none --user "$(id -u):$(id -g)" -v "$media:/out" \
  --entrypoint /opt/velvet-media/bin/ffmpeg "$UPSTREAM_SERVER_IMAGE" -hide_banner -loglevel error -y \
  -f lavfi -i "testsrc2=size=1280x720:rate=30:duration=10" \
  -f lavfi -i "sine=frequency=440:sample_rate=48000:duration=10" \
  -c:v libx264 -pix_fmt yuv420p -c:a aac -b:a 128k -shortest -movflags +faststart \
  /out/bloem-smoke.mp4
: > "$media/.velvet-smoke-fixture"
umask 077

# A throwaway .env when there is none: generated secrets, sign-in off (run-smoke.sh turns it off
# for the stack too, but preflight reads .env), and paths inside the work directory.
if [ ! -e "$rc/.env" ]; then
  created_env=true
  sh "$root/scripts/generate-secrets.sh" "$rc" >/dev/null
  set_env() {
    grep -v "^$1=" "$rc/.env" > "$work/env.tmp" || true
    printf '%s=%s\n' "$1" "$2" >> "$work/env.tmp"
    cat "$work/env.tmp" > "$rc/.env"
    rm -f "$work/env.tmp"
  }
  set_env VELVET_MEDIA_PATH "$media"
  set_env VELVET_DATA_PATH "$work/data"
  set_env VELVET_DISABLE_AUTH true
  set_env VELVET_ALLOW_INSECURE_DEV_AUTH true
else
  echo "smoke: using the existing $rc/.env (unchanged)" >&2
fi

# release.env for local images, as deploy/rc/build-local-images.sh writes it.
{
  echo "VELVET_SERVER_IMAGE=$server_image"
  echo "VELVET_WEB_IMAGE=$web_image"
  echo "VELVET_SERVER_REVISION=$server_revision"
  echo "VELVET_WEB_REVISION=$web_revision"
  echo "VELVET_SERVER_IMAGE_ID=$(docker image inspect --format '{{.Id}}' "$server_image")"
  echo "VELVET_WEB_IMAGE_ID=$(docker image inspect --format '{{.Id}}' "$web_image")"
  echo "VELVET_POSTGRES_IMAGE=$postgres_image"
  echo "VELVET_POSTGRES_IMAGE_ID=${postgres_image##*@}"
  echo "VELVET_VALKEY_IMAGE=$valkey_image"
  echo "VELVET_VALKEY_IMAGE_ID=${valkey_image##*@}"
  echo "VELVET_INIT_IMAGE=$init_image"
  echo "VELVET_INIT_IMAGE_ID=${init_image##*@}"
} > "$rc/release.env"

# Two gaps in run-smoke.sh on a Linux Docker host, bridged by a docker shim first on PATH rather
# than by patching upstream files. run-smoke.sh exports VELVET_DATA_PATH (its data root) to every
# compose call; the shim acts only when that path is inside our work directory.
#  1. run-smoke.sh never creates the data root, and compose.yaml's long-syntax bind of it does not
#     ask Compose to: Docker Compose 2.26 (Debian's, on develop) refuses with "bind source path
#     does not exist". The shim creates it.
#  2. After `compose down`, its trap's `rm -rf` cannot remove data/postgres and data/valkey, which
#     the containers own (uid 70 and 999), so run-smoke.sh exits 1 after printing its success
#     line. After a `compose down` the shim removes those two directories as root in a container.
real_docker=$(command -v docker)
mkdir "$work/bin"
cat > "$work/bin/docker" <<EOF
#!/bin/sh
case "\${VELVET_DATA_PATH:-}" in
  "$work"/tmp/*) ours=true; mkdir -p "\$VELVET_DATA_PATH" ;;
  *) ours=false ;;
esac
status=0
"$real_docker" "\$@" || status=\$?
if [ "\$ours" = true ] && [ "\${1:-}" = compose ]; then
  case " \$* " in
    *" down "*) "$real_docker" run --rm --network none -v "\$VELVET_DATA_PATH:/data" "$init_image" \\
                  rm -rf /data/postgres /data/valkey >/dev/null 2>&1 || true ;;
  esac
fi
exit "\$status"
EOF
chmod +x "$work/bin/docker"

# run-smoke.sh's Go regression tests need PostgreSQL: test-postgres.sh run starts a throwaway
# server (as upstream CI does), passes its DSNs to the command and removes it afterwards.
# TMPDIR puts run-smoke.sh's data root inside the work directory, so cleanup can remove it.
PATH="$work/bin:$PATH" TMPDIR="$work/tmp" SMOKE_FIXTURE_MEDIA_PATH="$media" \
  sh "$root/apps/server/scripts/test-postgres.sh" run \
  sh -c 'echo "$$" > "$1/run-smoke.pid" && exec sh "$2/run-smoke.sh"' smoke "$work" "$rc"
