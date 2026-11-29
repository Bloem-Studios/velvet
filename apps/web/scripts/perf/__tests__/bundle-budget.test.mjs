// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  compareToBaseline,
  computeBundleMetrics,
  eagerAssetsFromHtml,
  formatTable,
  nextBaseline,
} from '../bundle-budget-lib.mjs';

const html = `<!doctype html><html><head>
<link rel="icon" href="/favicon.svg" />
<link rel="manifest" href="/manifest.webmanifest" />
<script src="/velvet-entry.js"></script>
<script type="module" crossorigin src="/assets/index-a.js"></script>
<link rel="modulepreload" crossorigin href="/assets/vendor-react-b.js">
<link rel="stylesheet" crossorigin href="/assets/index-c.css">
<link rel="prefetch" href="/assets/lazy-z.js">
<script src="https://cdn.example.com/x.js"></script>
</head></html>`;

describe('eagerAssetsFromHtml', () => {
  it('collects entry scripts, modulepreloads and stylesheets but not prefetch or remote', () => {
    expect(eagerAssetsFromHtml(html)).toEqual([
      'assets/index-a.js',
      'assets/index-c.css',
      'assets/vendor-react-b.js',
      'velvet-entry.js',
    ]);
  });
});

describe('computeBundleMetrics', () => {
  const manifest = {
    'index.html': {
      file: 'assets/index-a.js',
      src: 'index.html',
      isEntry: true,
      imports: ['_vendor-react-b.js'],
      dynamicImports: ['src/app/App.tsx', 'src/locales/en/messages.po'],
      css: ['assets/index-c.css'],
    },
    '_vendor-react-b.js': { file: 'assets/vendor-react-b.js' },
    'src/app/App.tsx': {
      file: 'assets/App-d.js',
      src: 'src/app/App.tsx',
      isDynamicEntry: true,
      imports: ['_vendor-react-b.js', '_router-e.js', 'index.html'],
      dynamicImports: ['src/app/pages/Homepage.tsx'],
    },
    '_router-e.js': {
      file: 'assets/router-e.js',
      dynamicImports: ['src/app/pages/Scene.tsx'],
    },
    'src/app/pages/Homepage.tsx': {
      file: 'assets/Homepage-f.js',
      src: 'src/app/pages/Homepage.tsx',
      isDynamicEntry: true,
      imports: ['_shared-g.js', 'src/app/App.tsx'],
      css: ['assets/Homepage-f.css'],
    },
    'src/app/pages/Scene.tsx': {
      file: 'assets/Scene-h.js',
      src: 'src/app/pages/Scene.tsx',
      isDynamicEntry: true,
      imports: ['_shared-g.js'],
    },
    '_shared-g.js': { file: 'assets/shared-g.js' },
    'src/locales/en/messages.po': { file: 'assets/messages-i.js', isDynamicEntry: true },
    'src/locales/ja/messages.po': {
      file: 'assets/messages-j.js',
      src: 'src/locales/ja/messages.po',
      isDynamicEntry: true,
    },
  };
  const sizes = {
    'velvet-entry.js': 1,
    'assets/index-a.js': 10,
    'assets/vendor-react-b.js': 100,
    'assets/index-c.css': 5,
    'assets/App-d.js': 20,
    'assets/router-e.js': 3,
    'assets/Homepage-f.js': 7,
    'assets/Homepage-f.css': 2,
    'assets/Scene-h.js': 11,
    'assets/shared-g.js': 4,
    'assets/messages-i.js': 50,
    'assets/messages-j.js': 60,
  };
  const metrics = computeBundleMetrics({
    html,
    manifest,
    assetFiles: Object.keys(sizes).filter((file) => file.startsWith('assets/')),
    sizeOf: (file) => sizes[file] ?? 0,
  });

  it('sums eager JS and CSS from index.html', () => {
    expect(metrics['eager.js']).toBe(111);
    expect(metrics['eager.css']).toBe(5);
  });

  it('measures the app shell without eager files', () => {
    expect(metrics['shell.js']).toBe(23);
  });

  it('measures each route group including shared chunks but not the shell', () => {
    expect(metrics['lazy:src/app/pages/Homepage.tsx']).toBe(7 + 2 + 4);
    expect(metrics['lazy:src/app/pages/Scene.tsx']).toBe(11 + 4);
    expect(metrics).not.toHaveProperty('lazy:src/locales/en/messages.po');
  });

  it('finds the router root by chunk name when Rollup emits it without a facade module', () => {
    const { 'src/app/App.tsx': app, ...rest } = manifest;
    const facadeless = {
      ...rest,
      'index.html': { ...rest['index.html'], dynamicImports: ['_App-d.js'] },
      '_App-d.js': { ...app, src: undefined, name: 'App' },
      'src/app/pages/Homepage.tsx': {
        ...rest['src/app/pages/Homepage.tsx'],
        imports: ['_shared-g.js', '_App-d.js'],
      },
    };
    const named = computeBundleMetrics({
      html,
      manifest: facadeless,
      assetFiles: [],
      sizeOf: (file) => sizes[file] ?? 0,
    });
    expect(named['shell.js']).toBe(23);
    expect(named['lazy:src/app/pages/Homepage.tsx']).toBe(13);
  });

  it('totals the app code and one locale catalog, the largest', () => {
    // Every emitted JS asset except the catalogs, then the larger of the two (ja, 60 bytes).
    expect(metrics['total.js']).toBe(10 + 100 + 20 + 3 + 7 + 11 + 4 + 60);
    expect(metrics['total.css']).toBe(7);
  });

  it('counts a catalog by its manifest key when Rollup gives it no src', () => {
    // The en catalog has no src; it is still a catalog, so it is not counted as app code.
    const enOnly = computeBundleMetrics({
      html,
      manifest: { 'src/locales/en/messages.po': manifest['src/locales/en/messages.po'] },
      assetFiles: ['assets/messages-i.js', 'assets/App-d.js'],
      sizeOf: (file) => sizes[file] ?? 0,
    });
    expect(enOnly['total.js']).toBe(20 + 50);
  });
});

describe('compareToBaseline', () => {
  it('allows growth up to the 1% tolerance and fails beyond it', () => {
    const { rows, regressed } = compareToBaseline(
      { a: 1010, b: 1011, c: 900, d: 5 },
      { a: 1000, b: 1000, c: 1000, e: 7 }
    );
    const status = Object.fromEntries(rows.map((row) => [row.name, row.status]));
    expect(status).toEqual({ a: 'ok', b: 'regressed', c: 'improved', d: 'new', e: 'removed' });
    expect(regressed.map((row) => row.name)).toEqual(['b']);
  });

  it('honours a custom tolerance', () => {
    expect(compareToBaseline({ a: 1040 }, { a: 1000 }, 0.05).regressed).toHaveLength(0);
  });
});

describe('nextBaseline', () => {
  it('only lowers existing metrics, records new ones and drops removed ones', () => {
    expect(nextBaseline({ a: 900, b: 1200, d: 5 }, { a: 1000, b: 1000, e: 7 })).toEqual({
      a: 900,
      b: 1000,
      d: 5,
    });
  });

  it('raises metrics only with allowRegression', () => {
    expect(nextBaseline({ b: 1200 }, { b: 1000 }, { allowRegression: true })).toEqual({ b: 1200 });
  });
});

describe('formatTable', () => {
  it('prints one row per metric with signed deltas', () => {
    const table = formatTable(compareToBaseline({ a: 1100 }, { a: 1000 }).rows);
    expect(table).toContain('metric');
    expect(table).toMatch(/a\s+1,000\s+1,100\s+\+100\s+regressed/);
  });
});
