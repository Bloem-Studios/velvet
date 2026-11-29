#!/usr/bin/env node
// Decides which areas a CI run must check, from the files changed since the
// last commit this workflow fully checked (docs/ci.md).
//
//   node scripts/ci/changed-areas.mjs <workflow-file>
//
// Writes `<area>=true|false` for every area, and `reason=`, to $GITHUB_OUTPUT,
// and a table to $GITHUB_STEP_SUMMARY. Every doubt runs everything: an event
// other than a push or a pull request, a re-run, no successful run to compare
// with, a base that is not an ancestor, any git or API error, and any changed
// path that no rule below knows. Only documentation runs nothing.
//
// The base of a push to main is the head of this workflow's last successful
// push run on main, not the previous push: a run cancelled by a newer push or
// one that failed leaves its changes to the next run. Every area of a
// successful run's head was either checked by that run or unchanged since an
// earlier successful run's head, so nothing goes unchecked between them. A
// pull request is compared with its base branch.
import { execFileSync } from 'node:child_process';
import { appendFileSync, realpathSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

export const AREAS = ['server', 'web', 'native', 'perf_server', 'perf_web'];

const all = () => new Set(AREAS);

// Scripts the native SDK generation and its check read, under apps/server/.
const nativeServerScripts = new Set([
  'scripts/generate-native-sdks.sh',
  'scripts/check-native-sdk-generation.sh',
  'scripts/prepare-native-openapi.mjs',
  'scripts/fix-generated-swift.mjs',
  'scripts/docker-host-path.sh',
]);

// Repository-level documentation: no job checks it.
const documentation = (path) =>
  path.startsWith('docs/') || (!path.includes('/') && path.endsWith('.md'));

// The areas one changed path needs checked.
export function areasFor(path) {
  // The workflows themselves and everything they run from the repository's
  // root: a change to CI checks everything.
  if (path.startsWith('.github/') || path.startsWith('scripts/') || path.startsWith('deploy/') ||
      path === 'Makefile' || path === 'package.json' || path === '.gitignore') {
    return all();
  }
  if (documentation(path)) {
    return new Set();
  }
  if (path.startsWith('apps/web/')) {
    return new Set(['web', 'perf_web']);
  }
  if (path.startsWith('apps/server/')) {
    const rest = path.slice('apps/server/'.length);
    const areas = new Set(['server']);
    // The API and its shared fixtures feed the TypeScript SDK the Web copies
    // and the native SDKs.
    if (rest.startsWith('api/')) {
      for (const area of ['web', 'perf_web', 'native']) areas.add(area);
    }
    if (rest.startsWith('sdk/typescript/')) {
      areas.add('web');
      areas.add('perf_web');
    } else if (rest.startsWith('sdk/') || rest.startsWith('LICENSES/') || nativeServerScripts.has(rest)) {
      areas.add('native');
    }
    // What the Go benchmarks build and their baseline.
    if (rest.endsWith('.go') || rest.startsWith('internal/') || rest.startsWith('cmd/') ||
        rest === 'go.mod' || rest === 'go.sum' || rest.startsWith('perf/') ||
        rest === 'scripts/test-postgres.sh' || rest === 'scripts/postgres-container.sh') {
      areas.add('perf_server');
    }
    return areas;
  }
  // Anything else, a new top-level directory included: check everything.
  return all();
}

// The areas a set of changed paths needs checked.
export function classify(paths) {
  const areas = new Set();
  for (const path of paths) {
    for (const area of areasFor(path)) areas.add(area);
  }
  return areas;
}

const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).trim();

function isAncestor(base) {
  try {
    execFileSync('git', ['merge-base', '--is-ancestor', base, 'HEAD']);
    return true;
  } catch {
    return false;
  }
}

// The head of this workflow's last successful push run on the branch.
async function lastSuccessfulHead(workflow, branch, environment) {
  const api = environment.GITHUB_API_URL ?? 'https://api.github.com';
  const url = `${api}/repos/${environment.GITHUB_REPOSITORY}/actions/workflows/${workflow}/runs` +
    `?branch=${encodeURIComponent(branch)}&event=push&status=success&per_page=1`;
  const response = await fetch(url, {
    headers: { Authorization: `Bearer ${environment.GITHUB_TOKEN}`, Accept: 'application/vnd.github+json' },
  });
  if (!response.ok) throw new Error(`listing successful ${workflow} runs: HTTP ${response.status}`);
  const runs = (await response.json()).workflow_runs ?? [];
  return runs[0]?.head_sha ?? '';
}

// Every area with the reason, or the areas the changed paths need.
export async function decide(workflow, environment = process.env) {
  const event = environment.GITHUB_EVENT_NAME;
  if (Number(environment.GITHUB_RUN_ATTEMPT ?? '1') > 1) {
    return { areas: all(), reason: 're-run: everything' };
  }
  let base;
  if (event === 'pull_request') {
    base = environment.VELVET_CI_PULL_REQUEST_BASE;
    if (!base) return { areas: all(), reason: 'pull request without a base: everything' };
  } else if (event === 'push') {
    const branch = environment.GITHUB_REF_NAME;
    base = await lastSuccessfulHead(workflow, branch, environment);
    if (!base) return { areas: all(), reason: `no successful ${workflow} run on ${branch}: everything` };
  } else {
    return { areas: all(), reason: `${event}: everything` };
  }
  if (base === git('rev-parse', 'HEAD')) {
    return { areas: all(), reason: 'the base is this commit: everything' };
  }
  if (!isAncestor(base)) {
    return { areas: all(), reason: `base ${base.slice(0, 12)} is not an ancestor: everything` };
  }
  // --no-renames: a moved file is its old path deleted and its new path
  // added, so both count. With rename detection git names only the new path,
  // and a Web file moved into docs/ would read as documentation.
  const paths = git('diff', '--name-only', '--no-renames', `${base}...HEAD`).split('\n').filter(Boolean);
  return { areas: classify(paths), reason: `${paths.length} files changed since ${base.slice(0, 12)}`, paths };
}

// decide, except that a filter that cannot decide checks everything: it
// never fails closed.
export async function decideSafely(workflow, environment = process.env) {
  try {
    return await decide(workflow, environment);
  } catch (error) {
    return { areas: all(), reason: `could not decide (${error.message}): everything` };
  }
}

// The problems with a run's jobs, for the workflow's result job, the one
// check a branch protection requires (docs/ci.md). needs is the result job's
// `needs` context; expected maps every other job to its area, or `always`.
// The areas come from the changes job, which must have succeeded and decided
// every area. A job whose area changed, or that always runs, must have
// succeeded; a job whose area did not change must have been skipped. So no
// failure, cancellation or misrouted condition passes as a skip.
export function verify(needs, expected) {
  const problems = [];
  const changes = needs.changes;
  if (changes?.result !== 'success') {
    return [`changes: ${changes?.result ?? 'missing'}; nothing was decided`];
  }
  for (const area of AREAS) {
    if (!['true', 'false'].includes(changes.outputs?.[area])) problems.push(`changes: no decision for ${area}`);
  }
  const jobs = Object.keys(needs).filter((job) => job !== 'changes');
  for (const job of jobs) {
    if (!(job in expected)) problems.push(`${job}: not mapped to an area`);
  }
  for (const [job, area] of Object.entries(expected)) {
    const result = needs[job]?.result;
    if (result === undefined) {
      problems.push(`${job}: not a need of the result job`);
      continue;
    }
    if (area !== 'always' && !AREAS.includes(area)) {
      problems.push(`${job}: unknown area ${area}`);
      continue;
    }
    const required = area === 'always' || changes.outputs?.[area] === 'true';
    const want = required ? 'success' : 'skipped';
    if (result !== want) problems.push(`${job}: ${result}, want ${want} (${area})`);
  }
  return problems;
}

async function main() {
  if (process.argv[2] === '--verify') {
    const needs = JSON.parse(process.env.VELVET_CI_NEEDS ?? '{}');
    const expected = Object.fromEntries(process.argv.slice(3).map((pair) => pair.split('=')));
    const problems = verify(needs, expected);
    for (const problem of problems) console.error(problem);
    if (problems.length > 0) process.exit(1);
    console.log(`Every job that had to run passed: ${Object.keys(expected).length} jobs.`);
    return;
  }
  const workflow = process.argv[2];
  if (!workflow) {
    console.error('usage: changed-areas.mjs <workflow-file> | --verify <job>=<area>...');
    process.exit(2);
  }
  const decision = await decideSafely(workflow);
  const lines = AREAS.map((area) => `${area}=${decision.areas.has(area)}`);
  lines.push(`reason=${decision.reason}`);
  console.log(lines.join('\n'));
  if (decision.paths) console.log(decision.paths.join('\n'));
  if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, lines.join('\n') + '\n');
  if (process.env.GITHUB_STEP_SUMMARY) {
    const table = AREAS.map((area) => `| ${area} | ${decision.areas.has(area) ? 'checked' : 'unchanged'} |`);
    appendFileSync(process.env.GITHUB_STEP_SUMMARY,
      `### Areas this run checks\n\n${decision.reason}\n\n| Area | |\n| --- | --- |\n${table.join('\n')}\n`);
  }
}

// Run as a script (through any symlink in its path), not when imported by the tests.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  await main();
}
