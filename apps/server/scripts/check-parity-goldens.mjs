// Fails CI's Stash parity step unless the go test -v log proves every golden
// ran and passed, fixture by fixture.
//
//   node scripts/check-parity-goldens.mjs <go-test-v.log> <manifest.json>
//
// A parent "--- PASS" is not enough: `-run 'Parent/^NoSuchFixture$'` passes a
// parent that ran no fixture, and a skipped fixture leaves its parent passing.
// So each required test must pass with no SKIP or FAIL at or beneath it, and
// the per-fixture goldens must report a PASS for exactly the fixtures the
// manifest lists (counted from the manifest, so a new fixture is required as
// soon as it is recorded).
import { readFileSync } from 'node:fs';

const [logPath, manifestPath] = process.argv.slice(2);
if (!logPath || !manifestPath) {
  console.error('usage: check-parity-goldens.mjs <go-test-v.log> <manifest.json>');
  process.exit(2);
}
const fixtures = JSON.parse(readFileSync(manifestPath, 'utf8')).fixtures ?? [];

// Go names a subtest after its argument with spaces made underscores.
const subtest = (name) => name.replaceAll(' ', '_');
const perFixture = {
  TestComputeCheapMatchesStashOnEveryFixture: fixtures,
  TestStoredFingerprintsMatchStash: fixtures.filter((fixture) => fixture.video),
  TestScannerRefusesFilesStashCannotOSHash: fixtures.filter((fixture) => fixture.stashError),
};
const required = [
  ...Object.keys(perFixture),
  // pHash on the pinned FFmpeg (internal/generatedassets).
  'TestStashPHashCompatibilityFixture',
  // OSHash and MD5 against Stash's own values (internal/fingerprint).
  'TestComputeCheapReturnsAuthoritativeAndStashCompatibleFingerprints',
  'TestOpenSubtitlesHashMatchesTheStashShortFileBehavior',
  'TestOpenSubtitlesHashMatchesStashV0311BoundaryVectors',
  'TestComputeCheapMatchesStashV0311BoundaryVectors',
  'TestComputeCheapRefusesFilesOfEightBytesOrFewer',
];

const resultLine = /^\s*--- (PASS|FAIL|SKIP): (\S+) \(/;
const results = new Map(); // test name -> set of outcomes
for (const line of readFileSync(logPath, 'utf8').split('\n')) {
  const match = line.match(resultLine);
  if (match) {
    const outcomes = results.get(match[2]) ?? new Set();
    outcomes.add(match[1]);
    results.set(match[2], outcomes);
  }
}

const problems = [];
for (const name of required) {
  if (!results.get(name)?.has('PASS')) problems.push(`${name} did not pass`);
  for (const [test, outcomes] of results) {
    if (test !== name && !test.startsWith(`${name}/`)) continue;
    for (const outcome of ['FAIL', 'SKIP']) {
      if (outcomes.has(outcome)) problems.push(`${test} reported ${outcome}`);
    }
  }
}
for (const [parent, expected] of Object.entries(perFixture)) {
  if (expected.length === 0) problems.push(`the manifest lists no fixture for ${parent}`);
  for (const fixture of expected) {
    const name = `${parent}/${subtest(fixture.file)}`;
    if (!results.get(name)?.has('PASS')) problems.push(`${name} did not pass`);
  }
  const passed = [...results].filter(([test, outcomes]) => test.startsWith(`${parent}/`) && outcomes.has('PASS'));
  if (passed.length !== expected.length) {
    problems.push(`${parent}: ${passed.length} fixture subtests passed, the manifest lists ${expected.length}`);
  }
}

if (problems.length > 0) {
  for (const problem of problems) console.error(`parity goldens: ${problem}`);
  process.exit(1);
}
const fixtureCount = Object.values(perFixture).reduce((total, list) => total + list.length, 0);
console.log(`parity goldens: ${required.length} tests and ${fixtureCount} fixture subtests passed`);
