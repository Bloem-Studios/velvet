import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import { createCanonicalLibraryFake } from '../../../test/canonicalLibraryFake';
import { catalogPerformersQueryOptions, catalogScenesQueryOptions } from '../catalogQueryOptions';

const library = vi.hoisted(() => ({
  fake: null as null | ReturnType<
    typeof import('../../../test/canonicalLibraryFake').createCanonicalLibraryFake
  >,
}));

vi.mock('../../velvet/canonicalScenesSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../velvet/canonicalScenesSdk')>()),
  listVelvetLibraries: () => library.fake!.listVelvetLibraries(),
  listCanonicalScenes: (
    ...args: Parameters<NonNullable<typeof library.fake>['listCanonicalScenes']>
  ) => library.fake!.listCanonicalScenes(...args),
}));

// Name order puts the busiest performer last, so a name-sorted first page would miss it.
const performer = (id: string, name: string, sceneCount: number) => ({
  id,
  libraryId: 'lib-1',
  kind: 'performer',
  name,
  description: '',
  sceneCount,
  artworkState: 'missing',
  artworkUrl: '',
  parentId: null,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
});

const directoryPages = vi.hoisted(() => [] as Array<Record<string, unknown>>);

// Core sorts and limits the one page the rail shows, as summary rows;
// this stands in for it.
vi.mock('../../admin/catalogEntitiesApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../admin/catalogEntitiesApi')>()),
  listCatalogEntityDirectorySummary: async (
    _libraryId: string,
    _kind: string,
    _signal: AbortSignal | undefined,
    filters: { sort?: string; direction?: string; limit: number }
  ) => {
    directoryPages.push(filters);
    const all = [
      performer('p-a', 'Alpha', 1),
      performer('p-b', 'Bravo', 2),
      performer('p-c', 'Charlie', 3),
      performer('p-z', 'Zulu', 90),
    ].sort((left, right) =>
      filters.direction === 'asc'
        ? left.sceneCount - right.sceneCount
        : right.sceneCount - left.sceneCount
    );
    return { items: all.slice(0, filters.limit), total: all.length };
  },
}));

describe('catalog scenes query', () => {
  it('fetches the page its cursor names, so a later page is not the first page again', async () => {
    library.fake = createCanonicalLibraryFake(150);
    const client = new QueryClient();

    const first = catalogScenesQueryOptions({ perPage: 50, sort: 'date', direction: 'DESC' });
    const firstPage = await client.fetchQuery(first);
    expect(firstPage.findScenes.count).toBe(150);
    expect(firstPage.findScenes.scenes[0].id).toBe('scene-000');
    expect(firstPage.nextCursor).toBe('50');

    const later = catalogScenesQueryOptions({
      cursor: '100',
      perPage: 50,
      sort: 'date',
      direction: 'DESC',
    });
    expect(later.queryKey).not.toEqual(first.queryKey);
    const laterPage = await client.fetchQuery(later);
    expect(laterPage.findScenes.count).toBe(150);
    expect(laterPage.findScenes.scenes.map((scene) => scene.id)).toContain('scene-130');
    expect(laterPage.nextCursor).toBeNull();
  });
});

describe('catalog performers query', () => {
  it('reads the most popular performers when asked for the scene count sort', async () => {
    library.fake = createCanonicalLibraryFake(1);
    const client = new QueryClient();

    const options = catalogPerformersQueryOptions({
      perPage: 2,
      sort: 'scene_count',
      direction: 'desc',
    });
    const result = await client.fetchQuery(options);
    expect(result.findPerformers.performers.map((entry) => entry.id)).toEqual(['p-z', 'p-c']);

    const ascending = await client.fetchQuery(
      catalogPerformersQueryOptions({ perPage: 2, sort: 'scene_count', direction: 'asc' })
    );
    expect(ascending.findPerformers.performers.map((entry) => entry.id)).toEqual(['p-a', 'p-b']);
    expect(directoryPages).toEqual([
      { sort: 'sceneCount', direction: 'desc', limit: 2 },
      { sort: 'sceneCount', direction: 'asc', limit: 2 },
    ]);
  });
});
