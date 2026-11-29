#!/bin/sh
set -eu

output=${1:-transcode-conformance.json}
# GO_TEST runs the tests elsewhere, for example inside the shipped runtime
# image (scripts/test-in-runtime-image.sh); it defaults to go test.
${GO_TEST:-go test} -json ./internal/transcode ./internal/generatedassets ./internal/playback \
  -run 'Test(Resolve|GeneratedRendition|PlaybackTranscode|PlaybackHDR|PlaybackHardware|HardwareLab)' -count=1 -timeout 60m >"$output"
