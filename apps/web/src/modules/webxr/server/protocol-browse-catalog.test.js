import { describe, expect, it, vi } from 'vitest';

import {
  buildProtocolSceneFilter,
  createProtocolBrowseCatalog,
  mapProtocolSort,
  normalizeProtocolItemsQuery,
  scoreProtocolScene,
} from './protocol-browse-catalog.js';

describe('Protocol browse input normalization', () => {
  it('normalizes case variants and favorite filter conventions', () => {
    expect(
      normalizeProtocolItemsQuery({
        parentId: 'studio-7',
        startIndex: '10',
        limit: '500',
        sortBy: 'Name',
        sortOrder: 'Ascending',
        Filters: 'IsFavorite',
      })
    ).toMatchObject({
      parentId: 'studio-7',
      startIndex: 10,
      limit: 100,
      sortBy: 'Name',
      sortOrder: 'Ascending',
      hasFavoriteFilter: true,
    });
  });

  it('maps protocol filters and sorts into Stash filter language', () => {
    const input = normalizeProtocolItemsQuery({
      ParentId: 'tag-9',
      PersonIds: 'performer-1,performer-2',
      SortBy: 'Runtime',
    });

    expect(buildProtocolSceneFilter(input)).toEqual({
      tags: { modifier: 'INCLUDES', value: [9] },
      performers: { modifier: 'INCLUDES', value: [1, 2] },
    });
    expect(mapProtocolSort(input)).toEqual({ sort: 'duration', direction: 'DESC' });
  });
});

describe('scoreProtocolScene', () => {
  it('gives performer and title matches more catalog weight', () => {
    expect(
      scoreProtocolScene('ava', {
        title: 'Generic Scene',
        performers: [{ id: 'p1', name: 'Ava' }],
      })
    ).toBeGreaterThan(scoreProtocolScene('ava', { title: 'Brava Studio Scene' }));
  });
});

describe('createProtocolBrowseCatalog', () => {
  it('uses the desktop VR tag discovery vocabulary for Hub filtering', async () => {
    const graphqlFetch = vi.fn(async () => ({ findTags: { tags: [] } }));
    const catalog = createProtocolBrowseCatalog({ graphqlFetch });

    await catalog.getVRTags();

    expect(graphqlFetch.mock.calls.map((call) => call[1].tag_filter.name.value)).toEqual([
      '180',
      '360',
      'vr',
      'virtual',
    ]);
    for (const [query] of graphqlFetch.mock.calls) {
      expect(query).toContain('filter: { per_page: 100 }');
    }
  });

  it('loads recent and latest catalog sections through one read seam', async () => {
    const graphqlFetch = vi.fn(async (_query, variables) => ({
      findScenes: {
        count: 1,
        scenes: [{ id: variables.filter.sort, title: variables.filter.sort }],
      },
    }));
    const catalog = createProtocolBrowseCatalog({ graphqlFetch });

    await expect(catalog.getRecentlyAddedScenes(5)).resolves.toEqual([
      { id: 'created_at', title: 'created_at' },
    ]);
    await expect(catalog.getLatestReleaseScenes(5)).resolves.toEqual([
      { id: 'date', title: 'date' },
    ]);
  });

  it('returns user facts beside scene catalog results without formatting for one protocol', async () => {
    const graphqlFetch = vi.fn(async () => ({
      findScenes: {
        count: 1,
        scenes: [{ id: '42', title: 'Scene 42' }],
      },
    }));
    const userDataStore = {
      getUserData: vi.fn(async () => ({ scenes: [{ id: '42', title: 'Scene 42' }] })),
    };
    const playbackStore = {
      getAllPlaybackProgress: vi.fn(() => new Map([['42', { positionSeconds: 12 }]])),
    };
    const catalog = createProtocolBrowseCatalog({ graphqlFetch, userDataStore, playbackStore });

    await expect(catalog.getProtocolLibraryItems({ query: {}, userId: 'user-1' })).resolves.toEqual(
      {
        kind: 'scenes',
        scenes: [
          {
            scene: { id: '42', title: 'Scene 42' },
            playbackProgress: { positionSeconds: 12 },
            isFavorite: true,
          },
        ],
        total: 1,
        startIndex: 0,
      }
    );
  });

  it('keeps protocol search ranking out of the route Adapter', async () => {
    const graphqlFetch = vi.fn(async () => ({
      findScenes: {
        count: 2,
        scenes: [
          { id: '1', title: 'Background', performers: [{ id: 'p1', name: 'Ava' }] },
          { id: '2', title: 'No Match' },
        ],
      },
    }));
    const catalog = createProtocolBrowseCatalog({ graphqlFetch });

    await expect(catalog.getProtocolSearchHints({ searchTerm: 'ava', limit: 1 })).resolves.toEqual({
      scenes: [{ id: '1', title: 'Background', performers: [{ id: 'p1', name: 'Ava' }] }],
      total: 1,
    });
  });

  it('exposes first-class performer, studio, tag, and favorites library pages through the shared catalog', async () => {
    const graphqlFetch = vi.fn(async (query) => {
      if (query.includes('findPerformers')) {
        return {
          findPerformers: {
            count: 1,
            performers: [
              { id: '8', name: 'Performer One', image_path: '/performer.jpg', scene_count: 14 },
            ],
          },
        };
      }

      if (query.includes('findStudios')) {
        return {
          findStudios: {
            count: 1,
            studios: [{ id: '7', name: 'Studio One', image_path: '/studio.jpg', scene_count: 12 }],
          },
        };
      }

      if (query.includes('findTags')) {
        return {
          findTags: {
            count: 1,
            tags: [{ id: '9', name: 'VR180', image_path: '/tag.jpg', scene_count: 8 }],
          },
        };
      }

      throw new Error('unexpected query');
    });
    const userDataStore = {
      getUserData: vi.fn(async () => ({
        scenes: [{ id: '42', title: 'Favorite Scene' }],
      })),
    };
    const catalog = createProtocolBrowseCatalog({ graphqlFetch, userDataStore });

    await expect(catalog.getPerformersLibraryPage({ startIndex: 15, limit: 5 })).resolves.toEqual({
      performers: [
        { id: '8', name: 'Performer One', image_path: '/performer.jpg', scene_count: 14 },
      ],
      total: 1,
      startIndex: 15,
    });
    await expect(catalog.getStudiosLibraryPage({ startIndex: 10, limit: 5 })).resolves.toEqual({
      studios: [{ id: '7', name: 'Studio One', image_path: '/studio.jpg', scene_count: 12 }],
      total: 1,
      startIndex: 10,
    });
    await expect(catalog.getTagsLibraryPage({ startIndex: 5, limit: 5 })).resolves.toEqual({
      tags: [{ id: '9', name: 'VR180', image_path: '/tag.jpg', scene_count: 8 }],
      total: 1,
      startIndex: 5,
    });
    await expect(
      catalog.getFavoriteScenesPage({ userId: 'user-1', startIndex: 0, limit: 5 })
    ).resolves.toEqual({
      favorites: [{ id: '42', title: 'Favorite Scene' }],
      total: 1,
      startIndex: 0,
    });
  });

  it('exposes performer, studio, and tag scoped scene pages with playback progress and favorite state', async () => {
    const graphqlFetch = vi.fn(async (_query, variables) => ({
      findScenes: {
        count: 1,
        scenes: [
          { id: '42', title: variables.scene_filter.tags ? 'Tagged Scene' : 'Studio Scene' },
        ],
      },
    }));
    const userDataStore = {
      getUserData: vi.fn(async () => ({
        scenes: [{ id: '42', title: 'Favorite Scene' }],
      })),
    };
    const playbackStore = {
      getAllPlaybackProgress: vi.fn(() => new Map([['42', { positionSeconds: 33 }]])),
    };
    const catalog = createProtocolBrowseCatalog({ graphqlFetch, userDataStore, playbackStore });

    await expect(
      catalog.getPerformerScenePage({
        performerId: '8',
        userId: 'user-1',
        startIndex: 0,
        limit: 5,
      })
    ).resolves.toMatchObject({
      scenes: [{ scene: { id: '42' }, playbackProgress: { positionSeconds: 33 } }],
      total: 1,
    });
    await expect(
      catalog.getStudioScenePage({ studioId: '7', userId: 'user-1', startIndex: 0, limit: 5 })
    ).resolves.toEqual({
      scenes: [
        {
          scene: { id: '42', title: 'Studio Scene' },
          playbackProgress: { positionSeconds: 33 },
          isFavorite: true,
        },
      ],
      total: 1,
      startIndex: 0,
    });
    await expect(
      catalog.getTagScenePage({ tagId: '9', userId: 'user-1', startIndex: 5, limit: 5 })
    ).resolves.toEqual({
      scenes: [
        {
          scene: { id: '42', title: 'Tagged Scene' },
          playbackProgress: { positionSeconds: 33 },
          isFavorite: true,
        },
      ],
      total: 1,
      startIndex: 5,
    });
    expect(graphqlFetch).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({
        filter: expect.objectContaining({ page: 2, per_page: 5 }),
        scene_filter: { tags: { value: ['9'], modifier: 'INCLUDES' } },
      })
    );
    expect(graphqlFetch).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({
        scene_filter: { performers: { value: ['8'], modifier: 'INCLUDES' } },
      })
    );
  });

  it('resolves partial tag names for Hub search', async () => {
    const graphqlFetch = vi.fn(async () => ({
      findTags: {
        tags: [
          { id: '9', name: 'VR180' },
          { id: '10', name: 'VR180 Behind the Scenes' },
        ],
      },
    }));
    const catalog = createProtocolBrowseCatalog({ graphqlFetch });

    await expect(catalog.findMatchingTagIds('vr180')).resolves.toEqual(['9', '10']);
    await expect(catalog.findMatchingTagIds('vr1')).resolves.toEqual(['9', '10']);
  });
});
