import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

// Runs channel-tags.sh against scratch repositories holding the given release tags.
const script = join(dirname(fileURLToPath(import.meta.url)), 'channel-tags.sh');
const scratch = mkdtempSync(join(tmpdir(), 'velvet-channel-tags-'));
after(() => rmSync(scratch, { recursive: true, force: true }));

let repos = 0;
function channels(version, tags) {
  const repo = join(scratch, String(repos++));
  const git = (...args) => execFileSync('git', ['-C', repo, ...args], { stdio: 'pipe' });
  execFileSync('git', ['init', '-q', repo]);
  git('-c', 'user.name=t', '-c', 'user.email=t@example.invalid', 'commit', '-q', '--allow-empty', '-m', 't');
  for (const tag of tags) git('tag', tag);
  const run = spawnSync('sh', [script, version], { cwd: repo, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  return run.stdout.split('\n').filter(Boolean);
}

test('a beta moves beta but never latest', () => {
  assert.deepEqual(channels('v0.1.0-beta.1', ['v0.1.0-beta.1']), ['beta']);
});

test('a stable release moves latest and beta', () => {
  assert.deepEqual(channels('v0.1.0', ['v0.1.0-beta.2', 'v0.1.0-rc.1', 'v0.1.0']), ['latest', 'beta']);
});

test('an rc moves beta', () => {
  assert.deepEqual(channels('v0.1.0-rc.1', ['v0.1.0-beta.10', 'v0.1.0-rc.1']), ['beta']);
});

test('beta.10 is newer than beta.2', () => {
  assert.deepEqual(channels('v0.1.0-beta.10', ['v0.1.0-beta.2', 'v0.1.0-beta.10']), ['beta']);
  assert.deepEqual(channels('v0.1.0-beta.2', ['v0.1.0-beta.2', 'v0.1.0-beta.10']), []);
});

test('an older release never moves a tag back', () => {
  assert.deepEqual(channels('v0.0.9', ['v0.0.9', 'v0.1.0']), []);
  assert.deepEqual(channels('v0.1.0-rc.1', ['v0.1.0-rc.1', 'v0.1.0']), []);
});

test('a beta after a stable release moves beta only', () => {
  assert.deepEqual(channels('v0.2.0-beta.1', ['v0.1.0', 'v0.2.0-beta.1']), ['beta']);
});

test('a stable patch below a newer beta moves latest only', () => {
  assert.deepEqual(channels('v0.1.1', ['v0.1.0', 'v0.2.0-beta.1', 'v0.1.1']), ['latest']);
});

test('alpha and unknown kinds get no moving tags', () => {
  assert.deepEqual(channels('v0.1.0-alpha.1', ['v0.1.0-alpha.1']), []);
  assert.deepEqual(channels('v0.1.0-hotfix.1', ['v0.1.0-hotfix.1']), []);
});

test('a missing tag fails', () => {
  const repo = join(scratch, 'empty');
  execFileSync('git', ['init', '-q', repo]);
  assert.equal(spawnSync('sh', [script, 'v0.1.0'], { cwd: repo }).status, 1);
});
