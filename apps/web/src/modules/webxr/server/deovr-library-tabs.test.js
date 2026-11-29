import { describe, expect, it, vi } from 'vitest';

import {
  createDeoVRLibrary,
  createDeoVRPageCursors,
  DEOVR_GROUP_SIZE,
  DEOVR_PAGE_SIZE,
} from './deovr-library-tabs.js';
import { createDeoVRUrlAccess } from './deovr-transform.js';

const base = 'https://velvet.example';
const libraryId = '11111111-1111-4111-8111-111111111111';
const uuid = (index) => `00000000-0000-4000-8000-${String(index).padStart(12, '0')}`;

const item = (index, overrides = {}) => ({
  id: uuid(index),
  title: `Scene ${index}`,
  durationMs: 120_000,
  artworkState: 'ready',
  artworkUrl: `/api/v1/libraries/${libraryId}/generated-assets/art-${index}/content`,
  ...overrides,
});

const fakeCatalog = ({ scenes = 150, featured = true } = {}) => {
  const calls = [];
  return {
    calls,
    getLibraryId: vi.fn(async () => libraryId),
    listScenePage: vi.fn(async (params) => {
      calls.push(['listScenePage', params]);
      const page = params.cursor ? Number(params.cursor.split('-')[1]) : 1;
      const start = (page - 1) * params.limit;
      const count = Math.max(0, Math.min(scenes - start, params.limit));
      return {
        items: Array.from({ length: count }, (_, index) => item(start + index)),
        total: scenes,
        nextCursor: start + count < scenes ? `cursor-${page + 1}` : null,
      };
    }),
    listScenesByIds: vi.fn(async (ids) => {
      calls.push(['listScenesByIds', ids]);
      return ids.map((id) => item(Number(id.slice(-12)), { id }));
    }),
    listEntityDirectory: vi.fn(async (kind, params) => {
      calls.push(['listEntityDirectory', kind, params]);
      return [
        { id: uuid(900), name: `${kind} one`, sceneCount: 9 },
        { id: uuid(901), name: `${kind} empty`, sceneCount: 0 },
      ];
    }),
    listFeaturedCategories: vi.fn(async () => {
      calls.push(['listFeaturedCategories']);
      return featured ? [{ tagId: uuid(950), name: 'Outdoor', sceneCount: 5 }] : [];
    }),
  };
};

const fakeOwner = ({ mode = 'account', available = true } = {}) => {
  const paths = [];
  return {
    paths,
    json: vi.fn(async (path) => {
      paths.push(path);
      if (!available) {
        const error = new Error('unavailable');
        error.status = 503;
        throw error;
      }
      if (path === '/api/v1/user-settings/preferences') {
        return { value: { recommendationMode: mode }, updatedAt: '2026-01-01T00:00:00Z' };
      }
      if (path.startsWith(`/api/v1/libraries/${libraryId}/favorites`)) {
        return { items: [{ createdAt: 'x', scene: item(5) }], nextCursor: null };
      }
      if (path.startsWith(`/api/v1/libraries/${libraryId}/continue`)) {
        return { items: [{ positionMs: 1, durationMs: 2, scene: item(6) }], nextCursor: null };
      }
      if (path === '/api/v1/history') {
        return {
          items: [
            { sceneId: uuid(7), viewedAt: '2026-01-03T00:00:00Z', playCount: 1, watchedSeconds: 1 },
            { sceneId: uuid(8), viewedAt: '2026-01-02T00:00:00Z', playCount: 9, watchedSeconds: 1 },
          ],
        };
      }
      if (path === '/api/v1/playlists') {
        return { items: [{ id: 'list-1', name: 'Mine', itemCount: 3, firstSceneId: uuid(9) }] };
      }
      if (path === '/api/v1/playlists/list-1') {
        return {
          id: 'list-1',
          name: 'Mine',
          items: [
            { id: 'e1', sceneId: uuid(9) },
            { id: 'e2', unavailable: true },
            { id: 'e3', sceneId: uuid(10) },
          ],
        };
      }
      throw new Error(`unexpected ${path}`);
    }),
  };
};

const libraryFor = (catalog, owner = null, options = {}) =>
  createDeoVRLibrary({
    catalog,
    owner,
    access: createDeoVRUrlAccess({ baseUrl: base }),
    baseUrl: base,
    ...options,
  });

const names = (groups) => groups.map((group) => group.name);

describe('DeoVR library', () => {
  it('lists VR first with a 2D group, the owner groups and bounded entity groups', async () => {
    const groups = await libraryFor(fakeCatalog(), fakeOwner()).home();
    expect(names(groups)).toEqual([
      'Recently Added',
      'Latest Releases',
      '2D',
      'Favorites',
      'Continue Watching',
      'Recently Watched',
      'Most Played',
      'Studio: studio one',
      'Performer: performer one',
      'Category: Outdoor',
      'Playlist: Mine',
    ]);
    expect(groups[0].list).toHaveLength(DEOVR_PAGE_SIZE);
    expect(groups.find((group) => group.name === 'Studio: studio one').list).toHaveLength(
      DEOVR_GROUP_SIZE
    );
  });

  it('uses only documented entries: every one opens a video and has its length', async () => {
    const groups = await libraryFor(fakeCatalog(), fakeOwner()).home();
    for (const entry of groups.flatMap((group) => group.list)) {
      expect(Object.keys(entry).sort()).toEqual([
        'thumbnailUrl',
        'title',
        'videoLength',
        'video_url',
      ]);
      expect(entry.video_url).toMatch(/^https:\/\/velvet\.example\/deovr\/video\/[0-9a-f-]{36}$/);
      expect(entry.videoLength).toBe(120);
    }
  });

  it('pages a list by number, reading each page once its cursor is known', async () => {
    const catalog = fakeCatalog({ scenes: 350 });
    const library = libraryFor(catalog, null, { cursors: createDeoVRPageCursors() });
    const third = await library.listPage('recent', 3);
    expect(third.name).toBe('Recently Added (page 3)');
    expect(third.list[0].title).toBe('Scene 200');
    expect(catalog.listScenePage).toHaveBeenCalledTimes(3);
    const fourth = await library.listPage('recent', 4);
    expect(fourth.list.map((entry) => entry.title)).toEqual(
      Array.from({ length: 50 }, (_, index) => `Scene ${300 + index}`)
    );
    expect(catalog.listScenePage).toHaveBeenCalledTimes(4);
    expect(catalog.listScenePage).toHaveBeenLastCalledWith(
      expect.objectContaining({ cursor: 'cursor-4', sort: 'created_at', video: 'vr' })
    );
    await expect(library.listPage('recent', 9)).resolves.toMatchObject({ list: [] });
    await expect(library.listPage('unknown', 1)).resolves.toBeNull();
  });

  it('loads the library with a fixed number of Core reads, never one per scene', async () => {
    for (const scenes of [10, 5000]) {
      const catalog = fakeCatalog({ scenes });
      const owner = fakeOwner();
      await libraryFor(catalog, owner).home();
      // 3 scene lists, 2 directories, 1 featured read, 3 entity groups, 2 ID hydrations, and the
      // favorites and continue lookups that bring their frame formats.
      expect(catalog.calls).toHaveLength(13);
      // Preferences, favorites, continue, history, playlists, one playlist.
      expect(owner.paths).toHaveLength(6);
    }
  });

  it('shows history-based groups only while personalization is on', async () => {
    const off = names(await libraryFor(fakeCatalog(), fakeOwner({ mode: 'off' })).home());
    for (const name of ['Continue Watching', 'Recently Watched', 'Most Played']) {
      expect(off).not.toContain(name);
    }
    expect(off).toEqual(expect.arrayContaining(['Favorites', 'Playlist: Mine']));

    const on = await libraryFor(fakeCatalog(), fakeOwner()).home();
    const titles = (name) =>
      on.find((group) => group.name === name).list.map((entry) => entry.title);
    expect(titles('Most Played')).toEqual(['Scene 8', 'Scene 7']);
    expect(titles('Recently Watched')).toEqual(['Scene 7', 'Scene 8']);
    expect(titles('Playlist: Mine')).toEqual(['Scene 9', 'Scene 10']);

    expect(names(await libraryFor(fakeCatalog(), null).home())).toEqual([
      'Recently Added',
      'Latest Releases',
      '2D',
      'Studio: studio one',
      'Performer: performer one',
      'Category: Outdoor',
    ]);
    const unavailable = names(
      await libraryFor(fakeCatalog(), fakeOwner({ available: false })).home()
    );
    expect(unavailable).not.toContain('Favorites');
  });

  it('narrows every list to a requested video type', async () => {
    const catalog = fakeCatalog();
    const groups = await libraryFor(catalog, null, { video: 'flat' }).home();
    expect(names(groups)).not.toContain('2D');
    for (const [name, ...rest] of catalog.calls) {
      if (name === 'listScenePage') expect(rest[0].video).toBe('flat');
      // Core sorts by scene count and returns only the groups shown.
      if (name === 'listEntityDirectory') expect(rest[1]).toEqual({ video: 'flat', limit: 8 });
    }
    const studio = await libraryFor(catalog, null, { video: 'vr' }).entityScenes(
      'studio',
      uuid(900),
      'Studio One',
      1
    );
    expect(studio.name).toBe('Studio One');
    expect(catalog.listScenePage).toHaveBeenLastCalledWith(
      expect.objectContaining({ studioId: uuid(900), video: 'vr', limit: DEOVR_PAGE_SIZE })
    );
  });

  it('falls back to the most-used tags without featured categories', async () => {
    const groups = await libraryFor(fakeCatalog({ featured: false })).home();
    expect(names(groups)).toContain('Category: tag one');
  });

  it('uses only the newest 100 history entries', async () => {
    const catalog = fakeCatalog();
    const owner = fakeOwner();
    owner.json.mockImplementation(async (path) => {
      if (path === '/api/v1/user-settings/preferences')
        return { value: { recommendationMode: 'account' } };
      if (path === '/api/v1/history') {
        return {
          items: Array.from({ length: 150 }, (_, index) => ({
            sceneId: uuid(index),
            viewedAt: '2026-01-01T00:00:00Z',
            playCount: 1,
          })),
        };
      }
      return null;
    });
    const groups = await libraryFor(catalog, owner).home();
    const hydrated = catalog.calls
      .filter(([name]) => name === 'listScenesByIds')
      .flatMap(([, ids]) => ids);
    expect(hydrated).toHaveLength(100);
    expect(hydrated[99]).toBe(uuid(99));
    expect(groups.find((group) => group.name === 'Recently Watched').list).toHaveLength(100);
  });

  it('pages the owner favorites and continue lists by their cursors', async () => {
    const catalog = fakeCatalog();
    const owner = fakeOwner();
    owner.json.mockImplementation(async (path) => {
      if (path === '/api/v1/user-settings/preferences')
        return { value: { recommendationMode: 'account' } };
      const cursor = new URL(path, 'http://core').searchParams.get('cursor');
      if (path.includes('/favorites') || path.includes('/continue')) {
        return cursor === 'next'
          ? { items: [{ scene: item(201) }], nextCursor: null }
          : { items: [{ scene: item(200) }], nextCursor: 'next' };
      }
      return null;
    });
    const library = libraryFor(catalog, owner);
    for (const [key, name] of [
      ['favorites', 'Favorites'],
      ['continue', 'Continue Watching'],
    ]) {
      const second = await library.listPage(key, 2);
      expect(second).toEqual({
        name: `${name} (page 2)`,
        list: [expect.objectContaining({ title: 'Scene 201' })],
      });
    }
    expect(await libraryFor(catalog, null).listPage('favorites', 1)).toBeNull();
    owner.json.mockImplementation(async (path) =>
      path === '/api/v1/user-settings/preferences' ? { value: { recommendationMode: 'off' } } : null
    );
    expect(await library.listPage('continue', 1)).toBeNull();
  });

  it('leaves cubemap and right-first fisheye scenes out of favorites and continue', async () => {
    const catalog = fakeCatalog();
    const formats = {
      [uuid(300)]: [
        { projection: 'cubemap_360', stereoLayout: 'mono', eyeOrder: 'not_applicable' },
      ],
      [uuid(301)]: [
        { projection: 'fisheye_190', stereoLayout: 'side_by_side', eyeOrder: 'right_first' },
      ],
      [uuid(302)]: [
        { projection: 'equirectangular_180', stereoLayout: 'side_by_side', eyeOrder: 'left_first' },
      ],
    };
    catalog.listScenesByIds.mockImplementation(async (ids) => {
      catalog.calls.push(['listScenesByIds', ids]);
      return ids.map((id) => item(Number(id.slice(-12)), { id, presentationFormats: formats[id] }));
    });
    const owner = fakeOwner();
    const embedded = {
      items: [300, 301, 302].map((index) => ({ scene: item(index) })),
      nextCursor: null,
    };
    const original = owner.json.getMockImplementation();
    owner.json.mockImplementation(async (path) =>
      path.includes('/favorites?') || path.includes('/continue?') ? embedded : original(path)
    );
    const library = libraryFor(catalog, owner);
    const groups = await library.home();
    for (const name of ['Favorites', 'Continue Watching']) {
      expect(groups.find((group) => group.name === name).list.map((entry) => entry.title)).toEqual([
        'Scene 302',
      ]);
    }
    for (const key of ['favorites', 'continue']) {
      const page = await library.listPage(key, 1);
      expect(page.list.map((entry) => entry.title)).toEqual(['Scene 302']);
    }
    // A failed lookup is tried once more...
    catalog.listScenesByIds.mockRejectedValueOnce(new Error('blip'));
    expect((await library.listPage('favorites', 1)).list.map((entry) => entry.title)).toEqual([
      'Scene 302',
    ]);
    // ...and when it fails again nothing unclassified is listed (fail closed).
    catalog.listScenesByIds.mockRejectedValue(new Error('down'));
    for (const key of ['favorites', 'continue']) {
      expect((await library.listPage(key, 1)).list).toEqual([]);
    }
  });

  it('retries and fails closed on the history and playlist lookups too', async () => {
    const catalog = fakeCatalog();
    const owner = fakeOwner();
    const library = libraryFor(catalog, owner);
    const working = catalog.listScenesByIds.getMockImplementation();
    // One failure is retried: the lists are whole.
    catalog.listScenesByIds.mockRejectedValueOnce(new Error('blip'));
    expect((await library.listPage('history', 1)).list).toHaveLength(2);
    catalog.listScenesByIds.mockRejectedValueOnce(new Error('blip'));
    expect((await library.playlist('list-1', 'Mine', 1)).list).toHaveLength(2);
    // A lookup that keeps failing lists nothing and never fails the page.
    catalog.listScenesByIds.mockRejectedValue(new Error('down'));
    expect(await library.listPage('history', 1)).toEqual({ name: 'Recently Watched', list: [] });
    expect(await library.listPage('mostplayed', 1)).toEqual({ name: 'Most Played', list: [] });
    expect(await library.playlist('list-1', 'Mine', 1)).toEqual({ name: 'Mine', list: [] });
    const groups = await library.home();
    expect(names(groups)).not.toContain('Recently Watched');
    expect(names(groups)).not.toContain('Playlist: Mine');
    catalog.listScenesByIds.mockImplementation(working);
  });

  it('answers pages past the end or the bound empty, never as another page', async () => {
    const catalog = fakeCatalog();
    const owner = fakeOwner();
    owner.json.mockImplementation(async (path) => {
      if (path === '/api/v1/user-settings/preferences')
        return { value: { recommendationMode: 'account' } };
      const cursor = Number(new URL(path, 'http://core').searchParams.get('cursor') || 1);
      // Three pages of favorites.
      return {
        items: [{ scene: item(400 + cursor) }],
        nextCursor: cursor < 3 ? String(cursor + 1) : null,
      };
    });
    const library = libraryFor(catalog, owner);
    expect((await library.listPage('favorites', 3)).list.map((entry) => entry.title)).toEqual([
      'Scene 403',
    ]);
    expect(await library.listPage('favorites', 4)).toEqual({
      name: 'Favorites (page 4)',
      list: [],
    });
    owner.json.mockClear();
    for (const page of [51, 60, 999]) {
      expect(await library.listPage('favorites', page)).toEqual({
        name: `Favorites (page ${page})`,
        list: [],
      });
    }
    // Past the bound nothing is read at all.
    expect(owner.json).not.toHaveBeenCalled();
    catalog.listScenePage.mockClear();
    expect(await library.listPage('recent', 501)).toEqual({
      name: 'Recently Added (page 501)',
      list: [],
    });
    expect(catalog.listScenePage).not.toHaveBeenCalled();
  });

  it('leaves out scenes DeoVR cannot show', async () => {
    const catalog = fakeCatalog({ scenes: 2 });
    catalog.listScenePage.mockImplementation(async () => ({
      items: [
        item(1, { projections: ['cubemap_360'] }),
        item(2, { projections: ['equirectangular_180'] }),
      ],
      total: 2,
      nextCursor: null,
    }));
    const [recent] = await libraryFor(catalog).home();
    expect(recent.list.map((entry) => entry.title)).toEqual(['Scene 2']);
  });
});
