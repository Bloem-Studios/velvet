#!/bin/sh
set -eu

unset STASH_URL STASH_API_KEY VELVET_STASH_URL VELVET_STASH_API_KEY

# GO_TEST runs the tests elsewhere, for example inside the shipped runtime
# image (scripts/test-in-runtime-image.sh); it defaults to go test.
${GO_TEST:-go test} -count=1 \
  ./internal/pluginretirement \
  ./internal/metadata \
  ./internal/assisted \
  ./internal/dedupe \
  ./internal/generatedassets \
  ./internal/timedactions \
  ./internal/storage \
  ./internal/httpapi
