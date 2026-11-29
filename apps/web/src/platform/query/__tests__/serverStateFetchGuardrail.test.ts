import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const readSource = (path: string) => readFileSync(resolve(process.cwd(), path), 'utf8');

const serverStateViews = [
  'src/app/pages/Playlists.tsx',
  'src/app/pages/PlaylistDetail.tsx',
  'src/app/pages/Stats.tsx',
  'src/app/pages/sfw/SFWFolders.tsx',
  'src/components/DeviceTokenManager.tsx',
];

const intentionalDirectFetchViews = [
  'src/modules/jellyfin/pages/JellyfinLogin.tsx',
];

const findTsxSources = (directory: string): string[] =>
  readdirSync(resolve(process.cwd(), directory), { withFileTypes: true }).flatMap((entry) => {
    const path = `${directory}/${entry.name}`;

    if (entry.isDirectory()) return findTsxSources(path);
    return entry.name.endsWith('.tsx') && !entry.name.includes('.test.') ? [path] : [];
  });

describe('server-state fetch guardrail', () => {
  it('keeps migrated server-state views on TanStack Query contracts', () => {
    for (const path of serverStateViews) {
      const source = readSource(path);

      expect(source).toMatch(/use(Query|Mutation)/);
      expect(source).not.toMatch(/\bfetch\(/);
    }
  });

  it('documents the intentional direct-fetch boundary', () => {
    const direction = readSource('docs/tanstack-core.md');

    expect(direction).toContain('## Frontend Fetch Boundary');
    expect(direction).toContain(
      'Direct browser `fetch` remains appropriate only at explicit boundaries'
    );

    for (const path of intentionalDirectFetchViews) {
      expect(direction).toContain(path);
    }
  });

  it('does not allow undocumented direct fetches in React rendering code', () => {
    const directFetchViews = findTsxSources('src')
      .filter((path) => /\bfetch\s*\(/.test(readSource(path)))
      .map((path) => relative(process.cwd(), resolve(process.cwd(), path)).replaceAll('\\', '/'))
      .sort();

    expect(directFetchViews).toEqual([...intentionalDirectFetchViews].sort());
  });
});
