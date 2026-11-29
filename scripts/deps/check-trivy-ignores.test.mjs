import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

// The gate's wiring. The exception rules themselves are Go (apps/server/internal/trivyexceptions,
// with its tests), so they parse the YAML Trivy parses; this checks every entry point runs them
// before Trivy and that a scan which did not run never passes.
const here = dirname(fileURLToPath(import.meta.url));
const read = (path) => readFileSync(resolve(here, path), 'utf8');

test('the exception check is the Go checker, not a text match', () => {
  const wrapper = read('check-trivy-ignores.sh');
  assert.match(wrapper, /go run \.\/cmd\/velvet-trivy-exceptions/g);
  assert.equal(wrapper.match(/go run \.\/cmd\/velvet-trivy-exceptions/g).length, 2, 'in place and in the Go image');
  assert.doesNotMatch(wrapper, /\bawk\b/);
});

test('scan-images.sh checks the exceptions before any scan, and trivy-scan.sh refuses to run without it', () => {
  const gate = read('scan-images.sh');
  const check = gate.indexOf('sh scripts/deps/check-trivy-ignores.sh apps/server/.trivyignore.yaml apps/web/.trivyignore.yaml');
  assert.ok(check > 0, 'scan-images.sh checks both exception files');
  for (const run of ['exec sh scripts/deps/trivy-scan.sh', 'sh scripts/deps/trivy-scan.sh "$@"']) {
    assert.ok(gate.indexOf(run) > check, `${run} comes after the exception check`);
  }
  const scan = read('trivy-scan.sh');
  assert.ok(scan.indexOf('VELVET_SCAN_EXCEPTIONS_CHECKED') < scan.indexOf('scripts/trivy.sh'));
});

// The gate blocks on what the project chose (fixable HIGH and CRITICAL), and a scan that did not
// run never passes.
test('the gate fails on fixable HIGH and CRITICAL findings and never passes when Trivy cannot run', () => {
  const scan = read('trivy-scan.sh');
  assert.match(scan, /--ignore-unfixed --severity HIGH,CRITICAL --exit-code 2/);
  assert.match(scan, /--download-db-only/);
  assert.match(scan, /DID NOT RUN/);
  assert.match(scan, /\*\) broken=/);
  assert.match(scan, /image --ignorefile apps\/server\/\.trivyignore\.yaml --input "\$input"/);
  // Unpacked in the scanning shell: in a command substitution its EXIT trap would delete the
  // directory before Trivy read it.
  assert.doesNotMatch(scan, /\$\(image_input/);
  assert.match(scan, /rootfs --ignorefile apps\/server\/\.trivyignore\.yaml "\$1"/);
});

test('natively built deploys and releases run the gate before they pin or upload anything', () => {
  const build = read('../../deploy/compose/build-local-images.sh');
  const scanAt = build.indexOf('scripts/deps/scan-images.sh');
  assert.ok(scanAt > 0, 'build-local-images.sh runs the gate');
  assert.ok(scanAt < build.indexOf('> "$SCRIPT_DIR/release.env"'), 'before it writes the release pins');
  const release = read('../../.github/workflows/release-container.yml');
  assert.match(release, /VELVET_SCAN_DIRECT=1 sh \.\.\/\.\.\/scripts\/deps\/scan-images\.sh --archives/);
  assert.match(release, /VELVET_SCAN_DIRECT=1 sh \.\.\/\.\.\/scripts\/deps\/scan-images\.sh --rootfs "\$archive"/);
  // One OCI export per image: the archive that is scanned is the one uploaded
  // (TestReleaseUploadsTheScannedImages checks the order).
  assert.equal(release.match(/type=oci,dest=/g).length, 2);
});
