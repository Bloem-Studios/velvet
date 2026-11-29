#!/usr/bin/env node
// Bundle budget ratchet. Reads dist/ (run `npm run build` first), computes gzip bytes for the
// eagerly loaded assets, the app shell, each route-level lazy chunk group and the total (the app
// code plus the largest locale catalog), and compares them with perf/bundle-baseline.json (+1%
// tolerance). perf/README.md defines each metric.
//
//   node scripts/perf/bundle-budget.mjs                      check; exit 1 on regression
//   node scripts/perf/bundle-budget.mjs --update             lower the baseline (never raises)
//   node scripts/perf/bundle-budget.mjs --update --allow-regression   accept a larger bundle
//   node scripts/perf/bundle-budget.mjs --allow-regression   report but do not fail
//   --dist <dir> / --baseline <file> override paths.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  DEFAULT_TOLERANCE,
  compareToBaseline,
  formatTable,
  nextBaseline,
  readBundleMetrics,
} from './bundle-budget-lib.mjs';

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..');
const args = process.argv.slice(2);
const option = (name, fallback) => {
  const index = args.indexOf(name);
  return index >= 0 && args[index + 1] ? resolve(args[index + 1]) : fallback;
};
const update = args.includes('--update');
const allowRegression = args.includes('--allow-regression');
const distDir = option('--dist', resolve(webRoot, 'dist'));
const baselinePath = option('--baseline', resolve(webRoot, 'perf', 'bundle-baseline.json'));

let current;
try {
  current = readBundleMetrics(distDir);
} catch (error) {
  console.error(`bundle-budget: ${error.message}`);
  process.exit(2);
}

const stored = existsSync(baselinePath)
  ? JSON.parse(readFileSync(baselinePath, 'utf8'))
  : { tolerance: DEFAULT_TOLERANCE, metrics: {} };
const tolerance = stored.tolerance ?? DEFAULT_TOLERANCE;
const { rows, regressed } = compareToBaseline(current, stored.metrics ?? {}, tolerance);

console.log(`Bundle budget (gzip bytes, tolerance +${(tolerance * 100).toFixed(1)}%)`);
console.log(formatTable(rows));

if (update) {
  if (regressed.length > 0 && !allowRegression) {
    console.error(
      `\nRefusing to raise ${regressed.length} metric(s); pass --allow-regression to accept them.`
    );
  }
  const metrics = nextBaseline(current, stored.metrics ?? {}, { allowRegression });
  writeFileSync(
    baselinePath,
    `${JSON.stringify({ unit: 'gzip-bytes', tolerance, metrics }, null, 2)}\n`
  );
  console.log(`\nWrote ${baselinePath}`);
  process.exit(regressed.length > 0 && !allowRegression ? 1 : 0);
}

if (regressed.length > 0) {
  const names = regressed.map((row) => row.name).join(', ');
  if (allowRegression) {
    console.warn(`\nRegression allowed by --allow-regression: ${names}`);
    process.exit(0);
  }
  console.error(`\nBundle budget exceeded: ${names}`);
  console.error('Shrink the bundle, or run with --update --allow-regression if intended.');
  process.exit(1);
}

console.log('\nBundle budget OK.');
