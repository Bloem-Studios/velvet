import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { collectDependencies, renderReport, renovateVersionFromLog } from './renovate-report.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const digest = (hex) => `sha256:${hex.repeat(64 / hex.length)}`;

// The shape of Renovate's file report (reportType "file"), trimmed to what the report reads.
const report = {
  problems: [{ level: 40, msg: 'RE2 not usable, falling back to RegExp' }],
  repositories: {
    local: {
      problems: [{ level: 40, msg: 'GitHub token is required for some dependencies' }],
      packageFiles: {
        dockerfile: [{
          packageFile: 'apps/server/Dockerfile',
          deps: [
            { depName: 'debian', currentValue: 'trixie-slim', currentDigest: digest('a'), datasource: 'docker',
              updates: [{ updateType: 'digest', newValue: 'trixie-slim', newDigest: digest('b') }] },
            { depName: 'gcr.io/distroless/cc-debian13', currentDigest: digest('c'), datasource: 'docker',
              updates: [{ updateType: 'digest', newDigest: digest('d') }] },
          ],
        }],
        'custom.regex': [{
          packageFile: 'scripts/workflow-lint.sh',
          deps: [{ depName: 'debian', currentValue: 'trixie-slim', currentDigest: digest('a'), datasource: 'docker',
            updates: [{ updateType: 'digest', newValue: 'trixie-slim', newDigest: digest('b') }] }],
        }],
        npm: [{
          packageFile: 'apps/web/package.json',
          deps: [
            { depName: 'vite', currentValue: '^8.3.6', lockedVersion: '8.3.6', datasource: 'npm',
              updates: [{ updateType: 'minor', newValue: '^8.3.6', newVersion: '8.4.0' }] },
            { depName: 'react', currentValue: '19.3.0', lockedVersion: '19.3.0', datasource: 'npm', updates: [] },
            { depName: 'left-pad', currentValue: '1.0.0', datasource: 'npm', updates: [],
              warnings: [{ message: 'Failed to look up npm package left-pad' }] },
          ],
        }],
        gomod: [{
          packageFile: 'apps/server/go.mod',
          deps: [
            { depName: 'github.com/srwiley/oksvg', currentValue: 'v0.0.0-20221011165216-be6e8873101c',
              currentDigest: 'be6e8873101c', datasource: 'go',
              updates: [{ updateType: 'digest', newDigest: '7c888656762b' }] },
            { depName: 'golang.org/x/net', currentValue: 'v0.50.0', datasource: 'go', skipReason: 'disabled', updates: [] },
          ],
        }],
        'github-actions': [{
          packageFile: '.github/workflows/ci.yml',
          deps: [{ depName: 'actions/checkout', currentValue: 'v6.1.0', datasource: 'github-tags',
            skipReason: 'github-token-required', updates: [] }],
        }],
      },
    },
  },
};

test('a dependency pinned the same way in several files is one entry naming every file', () => {
  const debian = collectDependencies(report).filter((dep) => dep.name === 'debian');
  assert.equal(debian.length, 1);
  assert.deepEqual([...debian[0].files].sort(), ['apps/server/Dockerfile', 'scripts/workflow-lint.sh']);
});

test('the report lists stale image digests, newer releases, failures and what it could not check', () => {
  const markdown = renderReport(report, { renovateVersion: '44.255.2', date: '2026-11-26' });
  assert.match(markdown, /Generated 2026-11-26 by Renovate 44\.255\.2 on the local platform in lookup-only/);
  assert.match(markdown, /- 6 dependencies checked, 2 not checked/);
  assert.match(markdown, /- 2 digest-pinned images have a newer digest/);
  assert.match(markdown,
    /\| `debian` \| `trixie-slim` \| `sha256:aaaaaaaaaaaa` \| `sha256:bbbbbbbbbbbb` \| `apps\/server\/Dockerfile`, `scripts\/workflow-lint.sh` \|/);
  assert.match(markdown, /\| `gcr.io\/distroless\/cc-debian13` \| \(digest only\) \|/);
  // An in-range npm update shows the version, not the unchanged range.
  assert.match(markdown, /\| `vite` \| `\^8\.3\.6` \(locked `8\.3\.6`\) \| `8\.4\.0` \(minor\) \|/);
  // A Go pseudo-version's newer commit is a release, not a stale image.
  assert.match(markdown, /### Go[^#]*`github.com\/srwiley\/oksvg` \| `v0\.0\.0-[^`]+` \| `7c888656762b` \(newer commit\)/);
  assert.doesNotMatch(markdown.split('## Newer releases')[0], /oksvg/);
  assert.match(markdown, /## Lookups that failed[\s\S]*`left-pad`[\s\S]*Failed to look up npm package left-pad/);
  assert.match(markdown, /GitHub lookups need a token, and this run has none by design \(`github-token-required`\) \| 1 \| `actions\/checkout`/);
  assert.match(markdown, /- GitHub token is required for some dependencies/);
  assert.doesNotMatch(markdown, /RE2/);
  assert.doesNotMatch(markdown, /`react`/);
});

test('a run where every lookup failed says the report shows nothing', () => {
  const offline = { repositories: { local: { packageFiles: { npm: [{ packageFile: 'package.json', deps: [
    { depName: 'vite', currentValue: '8.3.6', datasource: 'npm', updates: [], warnings: [{ message: 'timeout' }] },
  ] }] } } } };
  assert.match(renderReport(offline), /\*\*Every lookup failed/);
});

test('the version comes from the log', () => {
  assert.equal(renovateVersionFromLog(' INFO: Renovate started\n       "renovateVersion": "44.255.2"\n'), '44.255.2');
  assert.equal(renovateVersionFromLog(''), 'unknown');
});

// The run must stay report-only whoever runs it: the local platform, lookups only, no token.
test('the Renovate run is local, lookup-only and gets no token', () => {
  const config = JSON.parse(readFileSync(resolve(here, 'renovate/config.json'), 'utf8'));
  assert.equal(config.platform, 'local');
  assert.equal(config.dryRun, 'lookup');
  assert.equal(config.onboarding, false);
  const inContainer = readFileSync(resolve(here, 'renovate-in-container.sh'), 'utf8');
  assert.match(inContainer, /renovate --platform=local --dry-run=lookup /);
  const report = readFileSync(resolve(here, 'report.sh'), 'utf8');
  assert.match(report, /dst=\$deps_root,readonly"/);
  const passed = [...report.matchAll(/--env "?([A-Z_0-9]+)/g)].map(([, name]) => name);
  assert.ok(passed.length > 0);
  for (const name of passed) {
    assert.doesNotMatch(name, /TOKEN|PASSWORD|SECRET|HOST_RULES|^RENOVATE_(?!CONFIG_FILE$)/, name);
  }
  const lock = JSON.parse(readFileSync(resolve(here, 'renovate/package-lock.json'), 'utf8'));
  const pinned = JSON.parse(readFileSync(resolve(here, 'renovate/package.json'), 'utf8')).dependencies.renovate;
  assert.match(pinned, /^\d+\.\d+\.\d+$/, 'Renovate is pinned to an exact version');
  assert.equal(lock.packages['node_modules/renovate'].version, pinned);
  const dockerfile = readFileSync(resolve(here, 'Dockerfile'), 'utf8');
  assert.match(dockerfile, /^FROM node:\d+-trixie-slim@sha256:[a-f0-9]{64}$/m, 'a digest-pinned Debian base');
  assert.match(dockerfile, /npm ci --ignore-scripts/);
});
