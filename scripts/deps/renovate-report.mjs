#!/usr/bin/env node
// Turns Renovate's file report into deps-report.md (`make deps-report`, scripts/deps/report.sh).
//
//   node scripts/deps/renovate-report.mjs <renovate-report.json> [renovate.log]
//
// Writes Markdown to stdout: stale image digests first, then newer releases by ecosystem, then
// what Renovate could not check and the problems it logged. A dependency pinned the same way in
// several files is one row naming every file.
import { readFileSync, realpathSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

const ecosystems = [
  ['Container images', (dep) => dep.datasource === 'docker'],
  ['Go', (dep) => dep.datasource === 'go' || dep.datasource === 'golang-version'],
  ['npm', (dep) => dep.datasource === 'npm'],
  ['GitHub Actions', (dep) => dep.datasource?.startsWith('github-')],
  ['Gradle and Maven', (dep) => dep.datasource === 'maven' || dep.datasource === 'gradle-version'],
];

// Expected on every run: the image installs Renovate without install scripts (scripts/deps/Dockerfile).
const expectedProblem = (problem) => /^RE2 not usable/.test(problem.msg ?? '');

const shortDigest = (digest) => (digest ? digest.replace(/^(sha256:)?([a-f0-9]{12})[a-f0-9]+$/, '$1$2') : '');
const code = (text) => (text ? '`' + String(text).replaceAll('`', "'") + '`' : '');
const cell = (text) => String(text).replaceAll('|', '\\|').replaceAll('\n', ' ');

function table(header, rows) {
  return [
    `| ${header.join(' | ')} |`,
    `| ${header.map(() => '---').join(' | ')} |`,
    ...rows.map((row) => `| ${row.map(cell).join(' | ')} |`),
  ].join('\n');
}

// Every dependency once, with the files that pin it exactly that way.
export function collectDependencies(report) {
  const byKey = new Map();
  for (const repository of Object.values(report.repositories ?? {})) {
    for (const [manager, files] of Object.entries(repository.packageFiles ?? {})) {
      for (const file of files) {
        for (const dep of file.deps ?? []) {
          const name = dep.depName ?? dep.packageName ?? dep.replaceString ?? '(unnamed)';
          const key = [dep.datasource, dep.packageName ?? name, dep.currentValue, dep.currentDigest, dep.skipReason]
            .join('\u0000');
          let entry = byKey.get(key);
          if (!entry) {
            entry = { ...dep, name, managers: new Set(), files: new Set() };
            byKey.set(key, entry);
          }
          entry.managers.add(manager);
          entry.files.add(file.packageFile);
        }
      }
    }
  }
  return [...byKey.values()].sort((a, b) => a.name.localeCompare(b.name) ||
    String(a.currentValue ?? '').localeCompare(String(b.currentValue ?? '')));
}

const fileList = (dep) => [...dep.files].sort().map(code).join(', ');

// A range shows the version its lockfile holds; a newer release shows the version, not the range
// Renovate would write (an in-range update keeps the range unchanged).
const current = (dep) => code(dep.currentValue ?? dep.currentVersion) +
  (dep.lockedVersion && dep.lockedVersion !== dep.currentValue ? ` (locked ${code(dep.lockedVersion)})` : '');
function newer(dep, update) {
  if (update.updateType === 'digest') return `${code(shortDigest(update.newDigest))} (newer commit)`;
  const value = dep.datasource === 'npm' ? update.newVersion ?? update.newValue : update.newValue ?? update.newVersion;
  return `${code(value)} (${update.updateType})`;
}

const skipExplanations = {
  'github-token-required': 'GitHub lookups need a token, and this run has none by design',
  'contains-variable': 'the reference is a variable',
  'unspecified-version': 'no version is pinned',
  disabled: 'off by default (indirect Go modules)',
  'invalid-value': 'not a registry reference',
  'invalid-version': 'not a version',
};

export function renderReport(report, { renovateVersion = 'unknown', date = new Date().toISOString().slice(0, 10) } = {}) {
  const deps = collectDependencies(report);
  const checked = deps.filter((dep) => !dep.skipReason);
  const withUpdates = checked.filter((dep) => dep.updates?.length);
  const isImageDigest = (dep, update) => dep.datasource === 'docker' && update.updateType === 'digest';
  const staleDigests = withUpdates.filter((dep) => dep.updates.some((update) => isImageDigest(dep, update)));
  const releases = withUpdates.filter((dep) => dep.updates.some((update) => !isImageDigest(dep, update)));
  const failed = checked.filter((dep) => dep.warnings?.length);
  const skipped = deps.filter((dep) => dep.skipReason);
  const problems = [...(report.problems ?? []),
    ...Object.values(report.repositories ?? {}).flatMap((repository) => repository.problems ?? [])]
    .filter((problem) => !expectedProblem(problem));

  const out = [];
  out.push('# Dependency freshness report', '');
  out.push(`Generated ${date} by Renovate ${renovateVersion} on the local platform in lookup-only ` +
    'dry-run mode (`make deps-report`). Nothing was changed, and no branch, pull request or issue ' +
    'was opened.', '');
  out.push(`- ${checked.length} dependencies checked, ${skipped.length} not checked`);
  out.push(`- ${staleDigests.length} digest-pinned images have a newer digest for the same tag`);
  out.push(`- ${releases.length} dependencies have a newer release`);
  if (failed.length) out.push(`- the lookup failed for ${failed.length} dependencies`);
  if (checked.length > 0 && failed.length === checked.length) {
    out.push('', '**Every lookup failed: Renovate could not reach the registries, so this report ' +
      'shows nothing about freshness.**');
  }
  out.push('');

  out.push('## Stale image digests', '');
  if (staleDigests.length) {
    out.push('The tag is unchanged and its image was rebuilt: usually base-image security fixes. ' +
      'Pin the newer digest everywhere listed.', '');
    out.push(table(['Image', 'Tag', 'Pinned', 'Newest', 'Files'], staleDigests.map((dep) => {
      const update = dep.updates.find((candidate) => candidate.updateType === 'digest');
      return [code(dep.name), code(dep.currentValue) || '(digest only)', code(shortDigest(dep.currentDigest)),
        code(shortDigest(update.newDigest)), fileList(dep)];
    })));
  } else {
    out.push('None.');
  }
  out.push('');

  out.push('## Newer releases', '');
  const shown = new Set();
  for (const [title, matches] of [...ecosystems, ['Other', () => true]]) {
    const rows = releases.filter((dep) => !shown.has(dep) && matches(dep));
    if (!rows.length) continue;
    rows.forEach((dep) => shown.add(dep));
    out.push(`### ${title}`, '');
    out.push(table(['Dependency', 'Current', 'Newer', 'Files'], rows.map((dep) => [
      code(dep.name),
      current(dep),
      dep.updates.filter((update) => !isImageDigest(dep, update)).map((update) => newer(dep, update)).join(', '),
      fileList(dep),
    ])));
    out.push('');
  }
  if (!shown.size) out.push('None.', '');

  if (failed.length) {
    out.push('## Lookups that failed', '');
    out.push(table(['Dependency', 'Current', 'Why', 'Files'], failed.map((dep) => [
      code(dep.name), code(dep.currentValue), dep.warnings.map((warning) => warning.message).join('; '), fileList(dep),
    ])));
    out.push('');
  }

  out.push('## Not checked', '');
  if (skipped.length) {
    const reasons = new Map();
    for (const dep of skipped) reasons.set(dep.skipReason, [...(reasons.get(dep.skipReason) ?? []), dep]);
    out.push(table(['Reason', 'Count', 'Dependencies'], [...reasons].sort(([a], [b]) => a.localeCompare(b))
      .map(([reason, list]) => [
        skipExplanations[reason] ? `${skipExplanations[reason]} (${code(reason)})` : code(reason),
        list.length,
        reason === 'github-token-required' || reason === 'contains-variable'
          ? [...new Set(list.map((dep) => dep.name))].sort().map(code).join(', ')
          : '',
      ])));
  } else {
    out.push('Nothing.');
  }
  out.push('');

  if (problems.length) {
    out.push('## Problems Renovate logged', '');
    for (const message of new Set(problems.map((problem) => problem.msg ?? problem.message ?? JSON.stringify(problem)))) {
      out.push(`- ${message}`);
    }
    out.push('');
  }
  return out.join('\n');
}

export function renovateVersionFromLog(log) {
  return log.match(/"renovateVersion":\s*"([^"]+)"/)?.[1] ?? 'unknown';
}

const invokedPath = process.argv[1] ? pathToFileURL(realpathSync(process.argv[1])).href : '';
if (import.meta.url === invokedPath) {
  const [reportPath, logPath] = process.argv.slice(2);
  if (!reportPath) {
    console.error('usage: renovate-report.mjs <renovate-report.json> [renovate.log]');
    process.exit(2);
  }
  const report = JSON.parse(readFileSync(reportPath, 'utf8'));
  const renovateVersion = logPath ? renovateVersionFromLog(readFileSync(logPath, 'utf8')) : undefined;
  process.stdout.write(renderReport(report, { renovateVersion }));
}
