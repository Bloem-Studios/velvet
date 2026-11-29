#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <output-directory>" >&2
  exit 2
fi

repository_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
. "$repository_root/scripts/docker-host-path.sh"
output_root=$1
# SHA-256 of standard input: coreutils on Debian, shasum on macOS.
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1
}

# OpenAPI Generator 7.27.0, the jar from Maven Central pinned by SHA-256 (Central
# publishes its SHA-1, 1c5eb64ca278d5b018342b15594353a6569fbc9a), on Debian's
# JRE in a digest-pinned Debian image. The image is built from this text and
# named by its hash, so it is built once per change and reused.
generator_jar=openapi-generator-cli-7.27.0.jar
generator_sha256=db9c4b738727698748746144394cb7ee96512fe50166555baaeeca9311ee1dba
generator_dockerfile="FROM debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f
RUN apt-get update && apt-get install -y --no-install-recommends openjdk-21-jre-headless \\
    && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:$generator_sha256 --chmod=0644 \\
    https://repo1.maven.org/maven2/org/openapitools/openapi-generator-cli/7.27.0/$generator_jar /opt/$generator_jar
ENTRYPOINT [\"java\", \"-jar\", \"/opt/$generator_jar\"]
"
generator_image=${OPENAPI_GENERATOR_IMAGE:-velvet-openapi-generator:$(printf '%s' "$generator_dockerfile" | sha256 | cut -c1-16)}
if ! docker image inspect "$generator_image" >/dev/null 2>&1; then
  # BuildKit only (ADD --checksum and --chmod): never the legacy builder, and loaded into the
  # engine whatever builder is selected.
  docker buildx version >/dev/null 2>&1 || {
    echo "generate-native-sdks: docker buildx is required (Debian: docker-buildx)" >&2
    exit 1
  }
  printf '%s' "$generator_dockerfile" | docker buildx build --load --quiet --tag "$generator_image" - >/dev/null
fi
generator_input=$(mktemp -d)
trap 'rm -rf "$generator_input"' EXIT

cp "$repository_root/api/openapi.yaml" "$generator_input/openapi.yaml"
node "$repository_root/scripts/prepare-native-openapi.mjs" "$generator_input/openapi.yaml"
cp "$repository_root"/sdk/generators/*.yaml "$generator_input/"

mkdir -p "$output_root"
for sdk in swift kotlin csharp; do
  mkdir -p "$output_root/$sdk"
  # An explicit memory limit: some container runtimes (Apple's container,
  # a VM per container) default to 1 GiB, and the generator's JVM, sized
  # from it, runs out of heap.
  docker run --rm --memory "${OPENAPI_GENERATOR_MEMORY:-4g}" \
    --user "$(id -u):$(id -g)" \
    --volume "$(docker_host_path "$generator_input"):/workspace:ro" \
    --volume "$(docker_host_path "$output_root"):/output" \
    "$generator_image" generate \
    --input-spec /workspace/openapi.yaml \
    --config "/workspace/$sdk.yaml" \
    --output "/output/$sdk" \
    --global-property apiTests=false,modelTests=false,apiDocs=false,modelDocs=false \
    >/dev/null
done

# Older OpenAPI Generator Swift URLSession templates assume every non-macOS
# target provides the Apple-only MobileCoreServices module. Linux Swift does
# not. Keep the import capability-gated (7.27+ already generates it that way) so
# the client remains buildable on the server CI platform as well as Apple platforms.
swift_url_session="$output_root/swift/Sources/VelvetServerSDK/Infrastructure/URLSessionImplementations.swift"
node "$repository_root/scripts/fix-generated-swift.mjs" "$swift_url_session"
grep -F '#if canImport(FoundationNetworking)' "$swift_url_session" >/dev/null
grep -F '#if canImport(MobileCoreServices)' "$swift_url_session" >/dev/null

# Keep the shared behavioral policy beside generated DTOs so native clients consume
# the same validation and presentation semantics as the TypeScript SDK.
cp "$repository_root/sdk/native/swift/"*.swift \
  "$output_root/swift/Sources/VelvetServerSDK/"
cp "$repository_root/sdk/native/kotlin/"*.kt \
  "$output_root/kotlin/src/main/kotlin/app/velvet/sdk/"

# Record which contract produced these SDKs so native clients can pin and drift-check them.
schema_sha=$(sha256 <"$repository_root/api/openapi.yaml")
source_commit=$(git -C "$repository_root" rev-parse HEAD 2>/dev/null || echo unknown)
if [ -n "$(git -C "$repository_root" status --porcelain -- api 2>/dev/null)" ]; then
  source_commit="$source_commit-dirty"
fi
for sdk in swift kotlin csharp; do
  cp "$repository_root/LICENSES/Apache-2.0.txt" "$output_root/$sdk/LICENSE"
  cp "$repository_root/sdk/NOTICE" "$output_root/$sdk/NOTICE"
  printf 'velvet-server %s openapi-sha256 %s generator %s\n' \
    "$source_commit" "$schema_sha" "$generator_jar@sha256:$generator_sha256" > "$output_root/$sdk/SDK_SOURCE"
done
