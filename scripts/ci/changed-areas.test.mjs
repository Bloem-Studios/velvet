// Tests for changed-areas.mjs: which jobs a change runs, and that
// every doubt runs everything. `node --test scripts/ci`; about half a second.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { test } from 'node:test';

import { AREAS, areasFor, classify, decideSafely } from './changed-areas.mjs';

const sorted = (areas) => [...areas].sort();

test('each kind of change runs the jobs whose inputs it is', () => {
  const cases = {
    // The Web and what it reads from the server.
    'apps/web/src/app/pages/Settings.tsx': ['perf_web', 'web'],
    'apps/web/perf/bundle-baseline.json': ['perf_web', 'web'],
    'apps/server/sdk/typescript/src/presentationPolicy.ts': ['perf_web', 'server', 'web'],
    'apps/server/api/fixtures/home-feed-cases.json': ['native', 'perf_web', 'server', 'web'],
    'apps/server/api/openapi.yaml': ['native', 'perf_web', 'server', 'web'],
    // The native SDKs' generator and sources.
    'apps/server/sdk/generators/swift.yaml': ['native', 'server'],
    'apps/server/sdk/native/swift/Offline.swift': ['native', 'server'],
    'apps/server/scripts/generate-native-sdks.sh': ['native', 'server'],
    'apps/server/LICENSES/Apache-2.0.txt': ['native', 'server'],
    // Server code, and what the Go benchmarks build.
    'apps/server/internal/storage/scenes.go': ['perf_server', 'server'],
    'apps/server/internal/storage/testdata/fixture.json': ['perf_server', 'server'],
    'apps/server/go.mod': ['perf_server', 'server'],
    'apps/server/perf/go-bench-baseline.json': ['perf_server', 'server'],
    'apps/server/scripts/test-postgres.sh': ['perf_server', 'server'],
    'apps/server/scripts/postgres-container.sh': ['perf_server', 'server'],
    'apps/server/Dockerfile': ['server'],
    'apps/server/docs/media-fingerprints.md': ['server'],
    // Documentation runs nothing.
    'docs/ci.md': [],
    'README.md': [],
    'CONTRIBUTING.md': [],
    // CI itself and the repository's shared scripts run everything.
    '.github/workflows/ci.yml': AREAS,
    '.github/actionlint.yaml': AREAS,
    'scripts/trivy.sh': AREAS,
    'scripts/ci/changed-areas.mjs': AREAS,
    'deploy/compose/preflight.sh': AREAS,
    Makefile: AREAS,
    // A path no rule knows runs everything.
    'apps/native/main.swift': AREAS,
    'tools/new.sh': AREAS,
  };
  for (const [path, want] of Object.entries(cases)) {
    assert.deepEqual(sorted(areasFor(path)), [...want].sort(), path);
  }
});

test('a push touching both apps runs both, and documentation alone runs nothing', () => {
  assert.deepEqual(sorted(classify(['apps/web/src/a.ts', 'apps/server/internal/b.go'])),
    ['perf_server', 'perf_web', 'server', 'web']);
  assert.deepEqual(sorted(classify(['docs/a.md', 'CONTRIBUTING.md'])), []);
  assert.deepEqual(sorted(classify(['docs/a.md', '.github/workflows/perf.yml'])), [...AREAS].sort());
});

test('every doubt runs everything', async () => {
  const everything = [...AREAS].sort();
  const cases = {
    'a manual run': { GITHUB_EVENT_NAME: 'workflow_dispatch' },
    'a scheduled run': { GITHUB_EVENT_NAME: 'schedule' },
    're-run of a pull request': { GITHUB_EVENT_NAME: 'pull_request', GITHUB_RUN_ATTEMPT: '2',
      VELVET_CI_PULL_REQUEST_BASE: 'abc' },
    'a pull request without a base': { GITHUB_EVENT_NAME: 'pull_request' },
    // No API is reachable here: the lookup fails, and the filter checks
    // everything rather than nothing.
    'a push whose base cannot be looked up': { GITHUB_EVENT_NAME: 'push', GITHUB_REF_NAME: 'main',
      GITHUB_API_URL: 'http://127.0.0.1:9', GITHUB_REPOSITORY: 'o/r', GITHUB_TOKEN: 'x' },
  };
  for (const [name, environment] of Object.entries(cases)) {
    const decision = await decideSafely('ci.yml', environment);
    assert.deepEqual(sorted(decision.areas), everything, `${name}: ${decision.reason}`);
  }
});

test('a pull request is compared with its base, which must be an ancestor', async () => {
  const repository = mkdtempSync(join(tmpdir(), 'changed-areas-'));
  const cwd = process.cwd();
  const run = (...args) => execFileSync('git', args, { cwd: repository, encoding: 'utf8' }).trim();
  const commit = (path, message) => {
    mkdirSync(join(repository, dirname(path)), { recursive: true });
    writeFileSync(join(repository, path), message);
    run('add', '.');
    run('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-q', '-m', message);
    return run('rev-parse', 'HEAD');
  };
  try {
    run('init', '-q');
    const base = commit('apps/server/internal/a.go', 'server');
    commit('apps/web/src/a.ts', 'web');
    process.chdir(repository);
    const decision = await decideSafely('ci.yml', { GITHUB_EVENT_NAME: 'pull_request',
      VELVET_CI_PULL_REQUEST_BASE: base });
    assert.deepEqual(sorted(decision.areas), ['perf_web', 'web'], decision.reason);
    // A base the head does not descend from: everything.
    run('checkout', '-q', '--orphan', 'unrelated');
    commit('docs/a.md', 'unrelated');
    const unrelated = await decideSafely('ci.yml', { GITHUB_EVENT_NAME: 'pull_request',
      VELVET_CI_PULL_REQUEST_BASE: base });
    assert.deepEqual(sorted(unrelated.areas), [...AREAS].sort(), unrelated.reason);
  } finally {
    process.chdir(cwd);
    rmSync(repository, { recursive: true, force: true });
  }
});

test('a push to main is compared with the last successful run, not the previous push', async () => {
  const repository = mkdtempSync(join(tmpdir(), 'changed-areas-'));
  const cwd = process.cwd();
  const run = (...args) => execFileSync('git', args, { cwd: repository, encoding: 'utf8' }).trim();
  const commit = (path, message) => {
    mkdirSync(join(repository, dirname(path)), { recursive: true });
    writeFileSync(join(repository, path), message);
    run('add', '.');
    run('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-q', '-m', message);
    return run('rev-parse', 'HEAD');
  };
  const { createServer } = await import('node:http');
  let green = '';
  let asked = '';
  const server = createServer((request, response) => {
    asked = request.url;
    response.setHeader('Content-Type', 'application/json');
    response.end(JSON.stringify({ workflow_runs: green ? [{ head_sha: green }] : [] }));
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const environment = { GITHUB_EVENT_NAME: 'push', GITHUB_REF_NAME: 'main', GITHUB_REPOSITORY: 'o/r',
    GITHUB_TOKEN: 'x', GITHUB_API_URL: `http://127.0.0.1:${server.address().port}` };
  try {
    run('init', '-q');
    green = commit('apps/web/src/a.ts', 'checked');
    // A server change whose run was canceled by the next push, then a Web
    // change: the server change is still checked.
    commit('apps/server/internal/a.go', 'cancelled');
    const head = commit('apps/web/src/b.ts', 'newest');
    process.chdir(repository);
    const decision = await decideSafely('ci.yml', environment);
    assert.match(asked, /\/repos\/o\/r\/actions\/workflows\/ci\.yml\/runs\?branch=main&event=push&status=success/);
    assert.deepEqual(sorted(decision.areas), ['perf_server', 'perf_web', 'server', 'web'], decision.reason);
    // The last successful run is this commit (a run started again): everything.
    green = head;
    const again = await decideSafely('ci.yml', environment);
    assert.deepEqual(sorted(again.areas), [...AREAS].sort(), again.reason);
    // No successful run yet: everything.
    green = '';
    const first = await decideSafely('ci.yml', environment);
    assert.deepEqual(sorted(first.areas), [...AREAS].sort(), first.reason);
  } finally {
    process.chdir(cwd);
    server.close();
    rmSync(repository, { recursive: true, force: true });
  }
});

test('the result job passes only what had to run and passed, and what was rightly skipped', async () => {
  const { verify } = await import('./changed-areas.mjs');
  const decided = (overrides = {}) => ({
    result: 'success',
    outputs: { server: 'true', web: 'false', native: 'false', perf_server: 'true', perf_web: 'false', ...overrides },
  });
  const expected = { 'server-tests': 'server', web: 'web', monorepo: 'always' };
  const needs = (results, changes = decided()) => ({
    changes,
    'server-tests': { result: results[0] },
    web: { result: results[1] },
    monorepo: { result: results[2] },
  });
  assert.deepEqual(verify(needs(['success', 'skipped', 'success']), expected), []);
  for (const [name, input, problems] of [
    ['a failed job', needs(['failure', 'skipped', 'success']), 1],
    ['a canceled job', needs(['cancelled', 'skipped', 'success']), 1],
    ['a needed job skipped', needs(['skipped', 'skipped', 'success']), 1],
    ['an always-on job skipped', needs(['success', 'skipped', 'skipped']), 1],
    ['an unneeded job that ran anyway', needs(['success', 'success', 'success']), 1],
    ['a failed changes job', needs(['skipped', 'skipped', 'success'], { result: 'failure', outputs: {} }), 1],
    ['an undecided area', needs(['success', 'skipped', 'success'], decided({ native: '' })), 1],
  ]) {
    assert.equal(verify(input, expected).length, problems, name);
  }
  // Every job the result job needs is mapped, and every mapped job is needed.
  assert.equal(verify({ ...needs(['success', 'skipped', 'success']), extra: { result: 'success' } }, expected).length, 1);
  assert.equal(verify(needs(['success', 'skipped', 'success']), { ...expected, missing: 'server' }).length, 1);
});

test('a moved file counts where it came from, not only where it went', async () => {
  // git diff detects a rename and names only the new path, so a Web file moved
  // into the docs would read as documentation and skip the Web. Both sides
  // count.
  const content = 'export const unchanged = "moved, not edited";\n'.repeat(20);
  for (const [from, to, want] of [
    ['apps/web/src/x.ts', 'apps/server/internal/x.ts', ['perf_server', 'perf_web', 'server', 'web']],
    ['apps/web/src/x.ts', 'docs/x.md', ['perf_web', 'web']],
    ['apps/server/api/openapi.yaml', 'docs/openapi.yaml', ['native', 'perf_web', 'server', 'web']],
  ]) {
    const repository = mkdtempSync(join(tmpdir(), 'changed-areas-'));
    const cwd = process.cwd();
    const run = (...args) => execFileSync('git', args, { cwd: repository, encoding: 'utf8' }).trim();
    const commit = (message) => {
      run('add', '-A');
      run('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-q', '-m', message);
      return run('rev-parse', 'HEAD');
    };
    try {
      run('init', '-q');
      mkdirSync(join(repository, dirname(from)), { recursive: true });
      writeFileSync(join(repository, from), content);
      const base = commit('original');
      mkdirSync(join(repository, dirname(to)), { recursive: true });
      run('mv', from, to);
      commit('moved');
      // git would report this as a rename.
      assert.match(run('diff', '--name-status', '-M', `${base}...HEAD`), /^R100/);
      process.chdir(repository);
      const decision = await decideSafely('ci.yml', { GITHUB_EVENT_NAME: 'pull_request',
        VELVET_CI_PULL_REQUEST_BASE: base });
      assert.deepEqual(sorted(decision.areas), want, `${from} -> ${to}: ${decision.reason}`);
    } finally {
      process.chdir(cwd);
      rmSync(repository, { recursive: true, force: true });
    }
  }
});
