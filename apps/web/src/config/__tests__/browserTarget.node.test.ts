// @vitest-environment node

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';
import browserslist from 'browserslist';

import { describe, expect, it } from 'vitest';

// Velvet Web supports every current browser: Chrome/Edge, Firefox, Safari on macOS,
// iOS, iPadOS and visionOS, and Quest Browser. The build targets Vite 8's default,
// 'baseline-widely-available' (Baseline Widely Available on 2026-01-01). The browserslist entry
// gives Autoprefixer the same floor, so CSS prefixes and JS syntax agree.
const VITE_BASELINE_FLOOR = {
  chrome: '111',
  edge: '111',
  firefox: '114',
  safari: '16.4',
  ios_saf: '16.4',
};

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const readWebFile = (relativePath: string) =>
  fs.readFileSync(path.join(webRoot, relativePath), 'utf8');

const compareVersions = (a: string, b: string) => {
  const left = a.split(/[.-]/).map(Number);
  const right = b.split(/[.-]/).map(Number);
  for (let i = 0; i < Math.max(left.length, right.length); i += 1) {
    const difference = (left[i] ?? 0) - (right[i] ?? 0);
    if (difference) return difference;
  }
  return 0;
};

const lowestVersions = (query: string | string[]) => {
  const lowest: Record<string, string> = {};
  for (const entry of browserslist(query)) {
    const [name, version] = entry.split(' ');
    if (!lowest[name] || compareVersions(version, lowest[name]) < 0) lowest[name] = version;
  }
  return lowest;
};

describe('browser target', () => {
  const packageJson = JSON.parse(readWebFile('package.json')) as { browserslist?: string[] };

  it('declares a browserslist so Autoprefixer has an explicit target', () => {
    expect(packageJson.browserslist?.length).toBeGreaterThan(0);
  });

  it("gives Autoprefixer the same browser floor as Vite's default build target", () => {
    expect(lowestVersions(packageJson.browserslist ?? [])).toMatchObject(VITE_BASELINE_FLOOR);
  });

  it("keeps Vite on its 'baseline-widely-available' default build target", () => {
    const viteConfig = readWebFile('vite.config.ts');
    expect(viteConfig).not.toMatch(/\btarget\s*:\s*['"](?:es|chrome|safari|firefox|edge)/);
    expect(viteConfig).not.toMatch(/build:\s*\{[^}]*\btarget\b/s);
  });
});
