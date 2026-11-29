// Bundle budget ratchet: pure helpers (node built-ins only) used by bundle-budget.mjs.
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { join, posix } from 'node:path';
import { gzipSync } from 'node:zlib';

export const DEFAULT_TOLERANCE = 0.01;
/**
 * Manifest chunks (by `src`, or by chunk `name` when Rollup gives the chunk no facade module)
 * whose lazy imports are the router's route-level chunk groups.
 */
export const ROUTE_ROOTS = ['src/app/App.tsx', 'App'];

const ASSET_PATTERN = /\.(?:js|css)$/;
/** A compiled Lingui catalog: one dynamically imported chunk per locale. */
export const LOCALE_CATALOG = /(?:^|\/)src\/locales\/[^/]+\/messages\.(?:po|js)$/;

export const gzipBytes = (buffer) => gzipSync(buffer, { level: 9 }).length;

/** Local JS/CSS referenced by index.html: entry scripts, modulepreload and stylesheets. */
export function eagerAssetsFromHtml(html) {
  const refs = new Set();
  const tagPattern = /<(script|link)\b[^>]*>/gi;
  for (const [tag, kind] of html.matchAll(tagPattern)) {
    const attr = kind.toLowerCase() === 'script' ? 'src' : 'href';
    const value = tag.match(new RegExp(`\\s${attr}="([^"]+)"`, 'i'))?.[1];
    if (!value || /^[a-z]+:\/\//i.test(value) || value.startsWith('//')) continue;
    if (kind.toLowerCase() === 'link' && !/\brel="(?:modulepreload|stylesheet)"/i.test(tag)) {
      continue;
    }
    const file = value.replace(/^\/+/, '').split(/[?#]/)[0];
    if (ASSET_PATTERN.test(file)) refs.add(file);
  }
  return [...refs].sort();
}

/** Files (JS + CSS) a manifest chunk needs before it can run, following static imports. */
export function staticClosure(manifest, key) {
  const files = new Set();
  const seen = new Set();
  const visit = (current) => {
    if (seen.has(current) || !manifest[current]) return;
    seen.add(current);
    const chunk = manifest[current];
    files.add(chunk.file);
    for (const css of chunk.css ?? []) files.add(css);
    for (const next of chunk.imports ?? []) visit(next);
  };
  visit(key);
  return files;
}

const sumBytes = (files, sizeOf, extension) =>
  [...files].filter((file) => file.endsWith(extension)).reduce((sum, f) => sum + sizeOf(f), 0);

/**
 * Computes gzip byte metrics from a build description. `sizeOf(file)` returns gzip bytes for a
 * dist-relative path; keeping IO out makes the metric rules unit-testable.
 */
export function computeBundleMetrics({
  html,
  manifest,
  assetFiles,
  sizeOf,
  routeRoots = ROUTE_ROOTS,
}) {
  const eager = new Set(eagerAssetsFromHtml(html));
  const metrics = {
    'eager.js': sumBytes(eager, sizeOf, '.js'),
    'eager.css': sumBytes(eager, sizeOf, '.css'),
  };

  const rootKeys = Object.keys(manifest).filter(
    (key) => routeRoots.includes(manifest[key].src) || routeRoots.includes(manifest[key].name)
  );
  const shell = new Set();
  for (const key of rootKeys) {
    for (const file of staticClosure(manifest, key)) if (!eager.has(file)) shell.add(file);
  }
  metrics['shell.js'] = sumBytes(shell, sizeOf, '.js');
  metrics['shell.css'] = sumBytes(shell, sizeOf, '.css');

  const loaded = new Set([...eager, ...shell]);
  const routeKeys = new Set();
  for (const key of rootKeys) {
    // The router may be split across the shell's static imports; include their lazies too,
    // but not the eager entry's (locale catalogs are not routes).
    const stack = [key];
    const seen = new Set();
    while (stack.length) {
      const current = stack.pop();
      const chunk = manifest[current];
      if (seen.has(current) || !chunk || eager.has(chunk.file)) continue;
      seen.add(current);
      for (const lazy of chunk.dynamicImports ?? []) routeKeys.add(lazy);
      stack.push(...(chunk.imports ?? []));
    }
  }
  for (const key of rootKeys) routeKeys.delete(key);
  for (const key of routeKeys) {
    const chunk = manifest[key];
    if (!chunk) continue;
    const files = [...staticClosure(manifest, key)].filter((file) => !loaded.has(file));
    // Facadeless chunks have hashed keys; their chunk name is the stable label.
    metrics[`lazy:${chunk.src ?? chunk.name ?? key}`] =
      sumBytes(files, sizeOf, '.js') + sumBytes(files, sizeOf, '.css');
  }

  // total.js is the app's code plus one locale catalog, the largest: a visitor loads only the
  // catalog of their own locale, so the other catalogs are not code anyone downloads together.
  const catalogs = new Set(
    Object.entries(manifest)
      .filter(([key, chunk]) => LOCALE_CATALOG.test(chunk.src ?? key))
      .map(([, chunk]) => chunk.file)
  );
  const appFiles = assetFiles.filter((file) => !catalogs.has(file));
  const largestCatalog = Math.max(0, ...[...catalogs].filter((f) => f.endsWith('.js')).map(sizeOf));
  metrics['total.js'] = sumBytes(appFiles, sizeOf, '.js') + largestCatalog;
  metrics['total.css'] = sumBytes(assetFiles, sizeOf, '.css');
  return metrics;
}

export function readBundleMetrics(distDir) {
  const indexPath = join(distDir, 'index.html');
  const manifestPath = join(distDir, '.vite', 'manifest.json');
  if (!existsSync(indexPath) || !existsSync(manifestPath)) {
    throw new Error(
      `Missing ${!existsSync(indexPath) ? indexPath : manifestPath}; run \`npm run build\` first.`
    );
  }
  const assetsDir = join(distDir, 'assets');
  const assetFiles = readdirSync(assetsDir)
    .filter((name) => ASSET_PATTERN.test(name) && statSync(join(assetsDir, name)).isFile())
    .map((name) => posix.join('assets', name));
  const cache = new Map();
  const sizeOf = (file) => {
    if (!cache.has(file)) {
      const full = join(distDir, file);
      cache.set(file, existsSync(full) ? gzipBytes(readFileSync(full)) : 0);
    }
    return cache.get(file);
  };
  return computeBundleMetrics({
    html: readFileSync(indexPath, 'utf8'),
    manifest: JSON.parse(readFileSync(manifestPath, 'utf8')),
    assetFiles,
    sizeOf,
  });
}

/**
 * Compares metrics against a baseline. A metric regresses when it exceeds baseline * (1 + tol).
 * Metrics missing from the baseline are reported as `new` and do not fail.
 */
export function compareToBaseline(current, baseline, tolerance = DEFAULT_TOLERANCE) {
  const names = [...new Set([...Object.keys(baseline), ...Object.keys(current)])].sort();
  const rows = names.map((name) => {
    const base = baseline[name];
    const value = current[name];
    if (value === undefined) return { name, baseline: base, current: undefined, status: 'removed' };
    if (base === undefined) return { name, baseline: undefined, current: value, status: 'new' };
    const limit = Math.floor(base * (1 + tolerance));
    const status = value > limit ? 'regressed' : value < base ? 'improved' : 'ok';
    return { name, baseline: base, current: value, limit, status };
  });
  return { rows, regressed: rows.filter((row) => row.status === 'regressed') };
}

/**
 * Next baseline for `--update`: lowers improved metrics, records new ones, drops removed ones,
 * and keeps the old value for regressions unless `allowRegression` is set.
 */
export function nextBaseline(current, baseline, { allowRegression = false } = {}) {
  const next = {};
  for (const name of Object.keys(current).sort()) {
    const base = baseline[name];
    next[name] =
      base === undefined || allowRegression ? current[name] : Math.min(base, current[name]);
  }
  return next;
}

const formatBytes = (value) => (value === undefined ? '-' : value.toLocaleString('en-US'));

export function formatTable(rows) {
  const header = ['metric', 'baseline', 'current', 'delta', 'status'];
  const body = rows.map((row) => {
    const delta =
      row.baseline === undefined || row.current === undefined
        ? '-'
        : `${row.current - row.baseline >= 0 ? '+' : ''}${(row.current - row.baseline).toLocaleString('en-US')}`;
    return [row.name, formatBytes(row.baseline), formatBytes(row.current), delta, row.status];
  });
  const widths = header.map((h, i) => Math.max(h.length, ...body.map((r) => r[i].length)));
  const line = (cells) =>
    cells
      .map((cell, i) => (i === 0 ? cell.padEnd(widths[i]) : cell.padStart(widths[i])))
      .join('  ');
  return [line(header), widths.map((w) => '-'.repeat(w)).join('  '), ...body.map(line)].join('\n');
}
