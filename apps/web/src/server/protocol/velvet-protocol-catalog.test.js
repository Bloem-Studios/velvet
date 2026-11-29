import { describe, expect, it, vi } from 'vitest';

import { createVelvetProtocolCatalog } from './velvet-protocol-catalog.js';

const libraryId = '11111111-1111-4111-8111-111111111111';
const sceneId = '22222222-2222-4222-8222-222222222222';
const performerId = '33333333-3333-4333-8333-333333333333';

const jsonResponse = (body, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });

describe('createVelvetProtocolCatalog', () => {
  it.each(['vr', 'flat'])(
    'uses Core presentation filtering for %s studio counts and scene pages',
    async (video) => {
      const fetchImpl = vi.fn(async (url) => {
        const target = new URL(url);
        expect(target.searchParams.get('video')).toBe(video);
        // Summary rows, one bounded page.
        if (target.pathname.endsWith('/entity-directory/summary')) {
          expect(target.searchParams.get('kind')).toBe('studio');
          expect(target.searchParams.get('limit')).toBe('50');
          return jsonResponse({
            items: [{ id: performerId, name: 'Mixed studio', sceneCount: 3 }],
            total: 1,
          });
        }
        if (target.pathname.endsWith('/scenes')) {
          expect(target.searchParams.getAll('studioId')).toEqual([performerId]);
          return jsonResponse({ items: [], total: 0, nextCursor: null });
        }
        throw new Error(`unexpected request ${url}`);
      });
      const catalog = createVelvetProtocolCatalog({
        baseUrl: 'http://velvet-server:8080',
        token: 'test',
        libraryId,
        fetchImpl,
      });
      const directory = await catalog.getStudiosLibraryPage({ video });
      expect(directory.total).toBe(1);
      expect(directory.studios[0].sceneCount).toBe(3);
      await expect(
        catalog.getStudioScenePage({ studioId: performerId, video })
      ).resolves.toMatchObject({ total: 0, scenes: [] });
      expect(fetchImpl).toHaveBeenCalledTimes(2);
    }
  );

  it('browses canonical scenes with stable opaque IDs and no Stash dependency', async () => {
    const fetchImpl = vi.fn(async (url, init) => {
      expect(init.headers).toMatchObject({
        Authorization: 'Bearer catalog-secret',
        'Velvet-API-Version': 'v1',
      });
      expect(String(url)).not.toContain('graphql');
      if (String(url).includes(`/api/v1/libraries/${libraryId}/scenes`)) {
        return jsonResponse({
          items: [
            {
              id: sceneId,
              libraryId,
              title: 'Canonical scene',
              createdAt: '2026-01-02T03:04:05Z',
              updatedAt: '2026-01-02T03:04:05Z',
              artworkState: 'ready',
              artworkUrl: `/api/v1/libraries/${libraryId}/generated-assets/asset-1/content`,
            },
          ],
          total: 1,
          targets: [],
          nextCursor: null,
        });
      }
      throw new Error(`unexpected URL ${url}`);
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'catalog-secret',
      libraryId,
      fetchImpl,
    });

    await expect(catalog.getProtocolLibraryItems({ query: {}, userId: 'viewer' })).resolves.toEqual(
      {
        kind: 'scenes',
        scenes: [
          expect.objectContaining({
            scene: expect.objectContaining({
              id: sceneId,
              title: 'Canonical scene',
              paths: expect.objectContaining({
                screenshot: `/api/v1/libraries/${libraryId}/generated-assets/asset-1/content`,
              }),
            }),
            isFavorite: false,
          }),
        ],
        total: 1,
        startIndex: 0,
      }
    );
  });

  it('hydrates detail and people through bounded canonical API calls', async () => {
    const fetchImpl = vi.fn(async (url) => {
      const path = new URL(String(url)).pathname;
      if (path === `/api/v1/scenes/${sceneId}`) {
        return jsonResponse({
          id: sceneId,
          library: { id: libraryId, name: 'Movies' },
          title: 'Detailed scene',
          createdAt: '2026-01-02T03:04:05Z',
          updatedAt: '2026-01-02T03:04:05Z',
          editions: [
            {
              id: 'edition-1',
              name: 'Main',
              position: 0,
              presentations: [
                {
                  id: 'presentation-1',
                  position: 0,
                  kind: 'flat',
                  projection: 'rectilinear',
                  horizontalFov: 0,
                  verticalFov: 0,
                  stereoLayout: 'mono',
                  eyeOrder: 'left-first',
                  lensProfile: '',
                  flatViewMode: 'native',
                  projectionEvidence: null,
                  renditions: [
                    {
                      id: 'rendition-1',
                      position: 0,
                      label: 'Original',
                      container: 'mp4',
                      videoCodec: 'h264',
                      audioCodec: 'aac',
                      subtitleCodec: '',
                      hdrFormat: '',
                      bitDepth: 8,
                      width: 1920,
                      height: 1080,
                      bitrate: 8000000,
                      durationMs: 90000,
                      blob: { id: 'blob-1', sha256: 'a'.repeat(64), size: 1234 },
                      availability: [],
                      seekAssets: [],
                      timedActions: [],
                    },
                  ],
                },
              ],
            },
          ],
          externalAliases: [],
          artworkState: 'missing',
          artworkUrl: '',
        });
      }
      if (path === `/api/v1/scenes/${sceneId}/relationships/performer`) {
        return jsonResponse({
          items: [{ id: performerId, libraryId, kind: 'performer', name: 'Actor One' }],
        });
      }
      if (path === `/api/v1/scenes/${sceneId}/relationships/studio`) {
        return jsonResponse({ items: [] });
      }
      if (path === `/api/v1/scenes/${sceneId}/relationships/tag`) {
        return jsonResponse({ items: [] });
      }
      throw new Error(`unexpected URL ${url}`);
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'catalog-secret',
      libraryId,
      fetchImpl,
    });

    await expect(catalog.getSceneById(sceneId)).resolves.toMatchObject({
      id: sceneId,
      title: 'Detailed scene',
      performers: [{ id: performerId, name: 'Actor One' }],
      files: [expect.objectContaining({ duration: 90, width: 1920, height: 1080, path: null })],
      presentation: expect.objectContaining({
        id: 'presentation-1',
        projection: 'rectilinear',
        stereoLayout: 'mono',
      }),
    });
    expect(fetchImpl).toHaveBeenCalledTimes(5);
  });

  it('names the player owner it reads a scene detail for, and only a well-formed one', async () => {
    const owner = 'a'.repeat(64);
    const seen = [];
    const fetchImpl = vi.fn(async (url, init) => {
      const path = new URL(String(url)).pathname;
      if (path === `/api/v1/scenes/${sceneId}`) {
        seen.push(init.headers['Velvet-Acting-Account']);
        return jsonResponse({
          id: sceneId,
          library: { id: libraryId, name: 'Movies' },
          title: 'Detailed scene',
          editions: [],
          externalAliases: [],
        });
      }
      // Relationship and marker reads stay plain catalog reads.
      expect(init.headers).not.toHaveProperty('Velvet-Acting-Account');
      return jsonResponse({ items: [] });
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'catalog-secret',
      libraryId,
      fetchImpl,
    });
    await catalog.getSceneById(sceneId, { actingAccount: owner });
    await catalog.getSceneById(sceneId);
    await catalog.getSceneById(sceneId, { actingAccount: 'not-a-digest' });
    expect(seen).toEqual([owner, undefined, undefined]);
  });

  it('fails closed when the internal catalog credential is absent', () => {
    expect(() =>
      createVelvetProtocolCatalog({
        baseUrl: 'http://velvet-server:8080',
        token: '',
        libraryId,
        fetchImpl: vi.fn(),
      })
    ).toThrow('catalog credential');
  });

  it('resolves a legacy Stash alias once and emits the canonical public ID', async () => {
    const fetchImpl = vi.fn(async (url) => {
      const parsed = new URL(String(url));
      if (parsed.pathname === '/api/v1/scenes/resolve') {
        expect(parsed.searchParams.get('namespace')).toBe('stash');
        expect(parsed.searchParams.get('externalId')).toBe('42');
        return jsonResponse({ sceneId });
      }
      if (parsed.pathname === `/api/v1/scenes/${sceneId}`) {
        return jsonResponse({
          id: sceneId,
          library: { id: libraryId, name: 'Movies' },
          title: 'Resolved scene',
          createdAt: '2026-01-02T03:04:05Z',
          updatedAt: '2026-01-02T03:04:05Z',
          editions: [],
          externalAliases: [{ namespace: 'stash', externalId: '42' }],
          artworkState: 'missing',
          artworkUrl: '',
        });
      }
      if (parsed.pathname.startsWith(`/api/v1/scenes/${sceneId}/relationships/`)) {
        return jsonResponse({ items: [] });
      }
      throw new Error(`unexpected URL ${url}`);
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'catalog-secret',
      libraryId,
      fetchImpl,
    });

    await expect(catalog.getSceneById('42')).resolves.toMatchObject({ id: sceneId });
  });
});

// Core answers a cursor page 409 directory_cursor_expired when the order it walks is gone; the
// adapter walks again from the first page instead of failing the headset's request.
describe('protocol entity pages when a directory cursor expires', () => {
  it('restarts the walk from the first page and returns the requested window', async () => {
    const rows = ['p-a', 'p-b', 'p-c', 'p-d'].map((id) => ({
      id,
      name: id,
      sceneCount: 1,
      artworkUrl: '',
    }));
    let expireOnce = true;
    const requested = [];
    const fetchImpl = vi.fn(async (url) => {
      const target = new URL(url);
      if (!target.pathname.endsWith('/entity-directory/summary'))
        throw new Error(`unexpected ${url}`);
      const cursor = target.searchParams.get('cursor');
      requested.push(cursor ?? 'first');
      if (cursor && expireOnce) {
        expireOnce = false;
        return jsonResponse({ error: { code: 'directory_cursor_expired' } }, 409);
      }
      const start = cursor ? 2 : 0;
      return jsonResponse({
        items: rows.slice(start, start + 2),
        total: rows.length,
        ...(start === 0 ? { nextCursor: 'c-2' } : {}),
      });
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'test',
      libraryId,
      fetchImpl,
    });
    const page = await catalog.getPerformersLibraryPage({ startIndex: 2, limit: 2 });
    expect(page.performers.map((performer) => performer.id)).toEqual(['p-c', 'p-d']);
    expect(page.total).toBe(4);
    expect(requested).toEqual(['first', 'c-2', 'first', 'c-2']);
  });
});

// A snapshot page whose entities were all deleted comes back empty with a nextCursor: the walk
// goes on to the rest instead of stopping there, and a cursor that comes back unchanged ends it
// rather than spinning (the headset silently lost the rest).
describe('protocol entity pages across an empty page', () => {
  const catalogAnswering = (answer) => {
    const requested = [];
    const fetchImpl = vi.fn(async (url) => {
      const cursor = new URL(url).searchParams.get('cursor');
      requested.push(cursor ?? 'first');
      return jsonResponse(answer(cursor));
    });
    const catalog = createVelvetProtocolCatalog({
      baseUrl: 'http://velvet-server:8080',
      token: 'test',
      libraryId,
      fetchImpl,
    });
    return { catalog, requested };
  };
  const row = (id) => ({ id, name: id, sceneCount: 1, artworkUrl: '' });

  it('continues past an empty page that still has a cursor', async () => {
    const { catalog, requested } = catalogAnswering((cursor) =>
      cursor
        ? { items: [row('p-c'), row('p-d')], total: 4 }
        : { items: [], total: 4, nextCursor: 'c-2' }
    );
    const page = await catalog.getPerformersLibraryPage({ startIndex: 0, limit: 2 });
    expect(page.performers.map((performer) => performer.id)).toEqual(['p-c', 'p-d']);
    expect(requested).toEqual(['first', 'c-2']);
  });

  it('stops when a cursor comes back unchanged', async () => {
    const { catalog, requested } = catalogAnswering(() => ({
      items: [],
      total: 4,
      nextCursor: 'same',
    }));
    const page = await catalog.getPerformersLibraryPage({ startIndex: 0, limit: 2 });
    expect(page.performers).toEqual([]);
    expect(requested.length).toBeLessThanOrEqual(3);
  });
});
