// @vitest-environment node

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

import { describe, expect, it } from 'vitest';

// OS text size reaches the page (respect-os-text-scale). Browsers that support the
// opt-in scale 1rem with the OS setting; the others ignore the meta and keep their default
// root size, and browser zoom works everywhere. Setting a root font size would block it.
const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const read = (relativePath: string) => fs.readFileSync(path.join(webRoot, relativePath), 'utf8');

const ruleBodies = (css: string, selector: RegExp) =>
  [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter(([, selectors]) => selector.test(selectors.trim()))
    .map(([, , body]) => body);

describe('OS text scale', () => {
  it('opts in to OS text scaling from index.html', () => {
    expect(read('index.html')).toMatch(/<meta\s+name="text-scale"\s+content="scale"\s*\/?>/);
  });

  it('never sets a root font size that would block the OS scale', () => {
    const css = read('src/index.css');
    for (const body of ruleBodies(css, /^(html|:root)$/)) {
      expect(body).not.toMatch(/font-size\s*:/);
    }
  });

  it('does not also read env(preferred-text-scale), which would scale twice', () => {
    expect(read('src/index.css')).not.toContain('preferred-text-scale');
  });
});
