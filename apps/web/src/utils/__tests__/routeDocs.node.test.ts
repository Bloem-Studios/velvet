// @vitest-environment node

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

import { describe, expect, it } from 'vitest';

// Big Screen, /tv, the /vr headset pages and /hub were removed. Only
// docs/vr-route-surfaces.md records the removed addresses; a local docs/superpowers/ is skipped.
const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const ROUTE_MAP = 'docs/vr-route-surfaces.md';

const livingDocs = (directory: string): string[] =>
  fs.readdirSync(path.join(webRoot, directory), { withFileTypes: true }).flatMap((entry) => {
    const relative = `${directory}/${entry.name}`;
    if (entry.isDirectory()) return relative === 'docs/superpowers' ? [] : livingDocs(relative);
    return entry.name.endsWith('.md') ? [relative] : [];
  });

describe('route docs after the Big Screen, /vr and /hub removals', () => {
  it('names no Big Screen, /tv, /vr or /hub page address outside the route map', () => {
    const stale = [...livingDocs('docs'), 'README.md']
      .filter((file) => file !== ROUTE_MAP)
      .filter((file) =>
        /\/bigscreen\b|`\/tv`|\/vr-landing|\/vr\/scene|`\/hub`/.test(
          fs.readFileSync(path.join(webRoot, file), 'utf8')
        )
      );

    expect(stale).toEqual([]);
  });

  it('has the route map record the /vr pages and /hub as removed, with /deovr current', () => {
    const routeMap = fs.readFileSync(path.join(webRoot, ROUTE_MAP), 'utf8');
    expect(routeMap).toMatch(/\| `\/deovr`\s*\| Protocol surface/);
    expect(routeMap).not.toMatch(/\| `\/(?:vr|hub)[^`]*`\s*\|/);
    expect(routeMap).toContain('the in-browser VR hub: `/hub`');
    expect(routeMap).toMatch(/`\/vr`, `\/vr-landing`[^\n]*\n[^\n]*`\/vr\/scene\/:id`/);
  });
});
