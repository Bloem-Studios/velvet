import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import { performerBrowseInfiniteQueryOptions } from '../performerQueryOptions';

// 150 performers in lib-1. Names sort the same way as their numbers; creation order is the
// reverse (performer 149 is the newest).
const performers = Array.from({ length: 150 }, (_, index) => ({
  id: `p-${String(index).padStart(3, '0')}`,
  name: `Performer ${String(index).padStart(3, '0')}`,
  description: '',
  sceneCount: index % 7,
  createdAt: new Date(Date.UTC(2026, 0, 1) + index * 60_000).toISOString(),
  artworkState: 'missing',
  artworkUrl: '',
}));

const directoryCalls = vi.hoisted(
  () =>
    [] as Array<{
      libraryId: string;
      sort?: string;
      direction?: string;
      limit: number;
      cursor?: string;
    }>
);

// Core's summary directory: it sorts (ties by name, then ID), pages with an opaque
// cursor and reports the total; browse only asks for pages and follows nextCursor.
vi.mock('../../admin/catalogEntitiesApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../admin/catalogEntitiesApi')>()),
  listCatalogEntityDirectorySummary: async (
    libraryId: string,
    _kind: string,
    _signal: AbortSignal | undefined,
    query: { sort?: string; direction?: string; limit: number; cursor?: string }
  ) => {
    directoryCalls.push({ libraryId, ...query });
    const rows = libraryId === 'lib-2' ? [...performers] : [];
    const sign = query.direction === 'desc' ? -1 : 1;
    const byName = (a: (typeof rows)[number], b: (typeof rows)[number]) =>
      a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
    rows.sort((a, b) => {
      if (query.sort === 'sceneCount') return sign * (a.sceneCount - b.sceneCount) || byName(a, b);
      if (query.sort === 'created_at')
        return sign * (a.createdAt.localeCompare(b.createdAt) || a.id.localeCompare(b.id));
      return sign * byName(a, b);
    });
    const start = query.cursor ? Number(query.cursor.replace('opaque-', '')) : 0;
    const items = rows
      .slice(start, start + query.limit)
      .map(({ id, name, sceneCount, artworkUrl }) => ({ id, name, sceneCount, artworkUrl }));
    const end = start + items.length;
    return {
      items,
      total: rows.length,
      ...(end < rows.length ? { nextCursor: `opaque-${end}` } : {}),
    };
  },
}));

const collectPages = async (options: ReturnType<typeof performerBrowseInfiniteQueryOptions>) => {
  const client = new QueryClient();
  await client.fetchInfiniteQuery({ ...options, pages: 10 });
  return client.getQueryData(options.queryKey)!.pages;
};

describe('performer browse query in a library larger than one page', () => {
  it('reads the given library, reports the server total, and reaches the last performer', async () => {
    const options = performerBrowseInfiniteQueryOptions({
      libraryId: 'lib-2',
      perPage: 25,
      sortBy: 'name',
      direction: 'ASC',
    });

    expect(options.queryKey[1]).toMatchObject({ libraryId: 'lib-2' });

    const pages = await collectPages(options);

    expect(directoryCalls.map((call) => call.libraryId)).toContain('lib-2');
    // Six pages of 25, each after the previous page's cursor; nothing else is downloaded.
    const calls = directoryCalls.filter((call) => call.libraryId === 'lib-2');
    expect(calls.map((call) => call.limit)).toEqual([25, 25, 25, 25, 25, 25]);
    expect(calls.map((call) => call.cursor ?? null)).toEqual([
      null,
      'opaque-25',
      'opaque-50',
      'opaque-75',
      'opaque-100',
      'opaque-125',
    ]);
    expect(pages).toHaveLength(6);
    expect(pages.every((page) => page.findPerformers.count === 150)).toBe(true);
    const names = pages.flatMap((page) => page.findPerformers.performers.map((p) => p.name));
    expect(names).toHaveLength(150);
    expect(names[0]).toBe('Performer 000');
    expect(names[130]).toBe('Performer 130');
    expect(names[149]).toBe('Performer 149');
    expect(pages[5].nextCursor).toBeNull();
  });

  it('applies the requested sort and direction', async () => {
    directoryCalls.length = 0;
    const byNameDesc = await collectPages(
      performerBrowseInfiniteQueryOptions({
        libraryId: 'lib-2',
        perPage: 25,
        sortBy: 'name',
        direction: 'DESC',
      })
    );
    expect(byNameDesc[0].findPerformers.performers[0].name).toBe('Performer 149');

    const oldestFirst = await collectPages(
      performerBrowseInfiniteQueryOptions({
        libraryId: 'lib-2',
        perPage: 25,
        sortBy: 'created_at',
        direction: 'ASC',
      })
    );
    expect(oldestFirst[0].findPerformers.performers[0].name).toBe('Performer 000');

    const newestFirst = await collectPages(
      performerBrowseInfiniteQueryOptions({
        libraryId: 'lib-2',
        perPage: 25,
        sortBy: 'created_at',
        direction: 'DESC',
      })
    );
    expect(newestFirst[0].findPerformers.performers[0].name).toBe('Performer 149');
    expect(
      directoryCalls.filter((call) => !call.cursor).map((call) => `${call.sort} ${call.direction}`)
    ).toEqual(['name desc', 'created_at asc', 'created_at desc']);
  });

  // Core's scene-count sort breaks ties by name, then ID, in either direction, so the browse
  // page and Core's one-page rails agree on tied performers.
  it('breaks scene-count ties by name then ID in both directions, as Core does', async () => {
    const names = async (direction: 'ASC' | 'DESC') =>
      (
        await collectPages(
          performerBrowseInfiniteQueryOptions({
            libraryId: 'lib-2',
            perPage: 25,
            sortBy: 'scene_count',
            direction,
          })
        )
      )
        .flatMap((page) => page.findPerformers.performers.map((p) => p.name))
        .slice(0, 3);
    expect(await names('DESC')).toEqual(['Performer 006', 'Performer 013', 'Performer 020']);
    expect(await names('ASC')).toEqual(['Performer 000', 'Performer 007', 'Performer 014']);
  });
});
