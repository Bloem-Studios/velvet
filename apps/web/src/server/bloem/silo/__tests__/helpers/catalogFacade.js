import crypto from 'node:crypto';
import http from 'node:http';
import { once } from 'node:events';

import express, { Router } from 'express';
import { vi } from 'vitest';

import { registerCatalogRoutes } from '../../catalog.js';
import { createCoreClient } from '../../core.js';
import { createIdMap } from '../../ids.js';
import { registerImageRoute } from '../../posters.js';
import { sendProblem } from '../../problem.js';
import { createUserCoreClient } from '../../userCore.js';
import { fakeClock, fakeStore } from './memoryStore.js';

// Harness for the Silo client catalog (catalog.js): the catalog routes and the card image route on a real HTTP
// server, a fake requireSiloUser (Bearer `user-token` signs in Ada), the real userCore client (Core as the user)
// and service-token core client, both over one fake Velvet Core whose answers follow apps/server/api/openapi.yaml
// (CanonicalSceneList, CanonicalScene, CatalogEntityDirectory, CatalogEntityGraph, ContinueList, FavoriteList,
// EntityFavoriteList, ViewingHistoryList, UserDataStatus, SceneResume, UserSettings, CatalogArtwork).

export const CORE = 'http://core.test';
export const POSTER_KEY = crypto.randomBytes(32).toString('base64');
export const USER_TOKEN = 'user-token';
export const PROTOCOL_TOKEN = `protocol-service-token-${'p'.repeat(20)}`;
export const SERVICE_TOKEN = `gateway-service-token-${'s'.repeat(20)}`;
export const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;

const uuid = (n) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;

export const LIB = Object.freeze({ movies: uuid(1001), scenes: uuid(1002), vr: uuid(1003) });
export const STUDIO = Object.freeze({
  big: uuid(2001), // top studio
  sub: uuid(2002), // child of big
  subsub: uuid(2003), // grandchild of big
  lonely: uuid(2004), // top studio, no scenes anywhere below: hidden
  parentOnly: uuid(2005), // top studio whose scenes are all in its child
  parentOnlyChild: uuid(2006),
  movieStudio: uuid(2007), // in the movie library
});
export const PERFORMER = Object.freeze({ ada: uuid(3001), bea: uuid(3002) });
export const TAG = Object.freeze({ blonde: uuid(4001), blocked: uuid(4002) });
export const SCENE = Object.freeze({
  movieA: uuid(5001),
  movieB: uuid(5002),
  movieC: uuid(5003),
  movieD: uuid(5004),
  movieE: uuid(5005),
  big2024a: uuid(5101),
  big2024b: uuid(5102),
  sub2024: uuid(5103),
  subsub2023: uuid(5104),
  bigUnknown: uuid(5105),
  parentOnly2022: uuid(5106),
  noStudio: uuid(5107),
  blocked: uuid(5108),
  vr1: uuid(5201),
});
export const RENDITION = Object.freeze({
  movieA1: uuid(6001),
  movieA2: uuid(6002),
  big2024a: uuid(6003),
});

const ref = (id, name) => ({ id, name });

const studioRow = (id, libraryId, name, parentId, sceneCount, createdAt) => ({
  id,
  libraryId,
  kind: 'studio',
  name,
  description: `${name} makes scenes.`,
  sceneCount,
  artworkState: 'ready',
  artworkUrl: `/api/v1/libraries/${libraryId}/generated-assets/logo-${id.slice(-4)}/content`,
  parentId,
  createdAt,
  updatedAt: createdAt,
});

function sceneRow(
  id,
  libraryId,
  title,
  {
    release = '',
    created,
    studios = [],
    performers = [],
    tags = [],
    ms = 1_800_000,
    cover = true,
  } = {}
) {
  return {
    id,
    libraryId,
    title,
    description: `${title} description`,
    ...(release ? { releaseDate: release } : {}),
    performers,
    studios,
    tags,
    durationMs: ms,
    width: 1920,
    height: 1080,
    cardRendition: {
      id: uuid(9000 + Number(id.slice(-4))),
      qualityClass: '1080p',
      projection: 'flat',
    },
    isVr: false,
    interactive: false,
    organized: true,
    createdAt: created,
    updatedAt: created,
    artworkState: cover ? 'ready' : 'missing',
    artworkUrl: cover
      ? `/api/v1/libraries/${libraryId}/generated-assets/cover-${id.slice(-4)}/content`
      : '',
  };
}

export function catalogFixture() {
  const S = LIB.scenes;
  const M = LIB.movies;
  const big = ref(STUDIO.big, 'Big Studio');
  const sub = ref(STUDIO.sub, 'Sub Studio');
  const subsub = ref(STUDIO.subsub, 'Subsub Studio');
  const parentOnlyChild = ref(STUDIO.parentOnlyChild, 'Child Only');
  const ada = ref(PERFORMER.ada, 'Ada Star');
  const bea = ref(PERFORMER.bea, 'Bea Star');
  const blonde = ref(TAG.blonde, 'Blonde');
  const blocked = ref(TAG.blocked, 'Blocked Tag');
  const scenes = [
    sceneRow(SCENE.movieA, M, 'Alpha Movie', {
      release: '2021-05-01',
      created: '2026-11-01T10:00:00Z',
      performers: [ada, bea],
      tags: [blonde],
      studios: [ref(STUDIO.movieStudio, 'Film House')],
      ms: 5_400_000,
    }),
    sceneRow(SCENE.movieB, M, 'Bravo Movie', {
      release: '2020-01-01',
      created: '2026-11-02T10:00:00Z',
    }),
    sceneRow(SCENE.movieC, M, 'Charlie Movie', { created: '2026-11-03T10:00:00Z', cover: false }),
    sceneRow(SCENE.movieD, M, 'Delta Movie', {
      release: '2019-01-01',
      created: '2026-11-04T10:00:00Z',
    }),
    sceneRow(SCENE.movieE, M, 'Echo Movie', {
      release: '2018-01-01',
      created: '2026-11-05T10:00:00.123456Z',
    }),
    sceneRow(SCENE.big2024a, S, 'Big One', {
      release: '2024-03-01',
      created: '2026-10-01T10:00:00Z',
      studios: [big],
      performers: [ada],
    }),
    sceneRow(SCENE.big2024b, S, 'Big Two', {
      release: '2024-07-01',
      created: '2026-10-02T10:00:00Z',
      studios: [big],
    }),
    sceneRow(SCENE.sub2024, S, 'Sub One', {
      release: '2024-05-01',
      created: '2026-10-03T10:00:00Z',
      studios: [sub],
    }),
    sceneRow(SCENE.subsub2023, S, 'Subsub One', {
      release: '2023-02-01',
      created: '2026-10-04T10:00:00Z',
      studios: [subsub],
      performers: [ada],
    }),
    sceneRow(SCENE.bigUnknown, S, 'Big Undated', {
      created: '2026-10-05T10:00:00Z',
      studios: [big],
    }),
    sceneRow(SCENE.parentOnly2022, S, 'Child Scene', {
      release: '2022-01-01',
      created: '2026-10-06T10:00:00Z',
      studios: [parentOnlyChild],
    }),
    sceneRow(SCENE.noStudio, S, 'Loose Scene', {
      release: '2025-01-01',
      created: '2026-10-07T10:00:00Z',
    }),
    sceneRow(SCENE.blocked, S, 'Blocked Scene', {
      release: '2024-01-01',
      created: '2026-10-08T10:00:00Z',
      studios: [big],
      tags: [blocked],
    }),
    sceneRow(SCENE.vr1, LIB.vr, 'VR One', {
      release: '2025-06-01',
      created: '2026-10-09T10:00:00Z',
    }),
  ];
  const studios = [
    studioRow(STUDIO.big, S, 'Big Studio', null, 4, '2026-01-01T00:00:00Z'),
    studioRow(STUDIO.sub, S, 'Sub Studio', STUDIO.big, 1, '2026-01-02T00:00:00Z'),
    studioRow(STUDIO.subsub, S, 'Subsub Studio', STUDIO.sub, 1, '2026-01-03T00:00:00Z'),
    studioRow(STUDIO.lonely, S, 'Lonely Studio', null, 0, '2026-01-04T00:00:00Z'),
    studioRow(STUDIO.parentOnly, S, 'Parent Only', null, 0, '2026-01-05T00:00:00Z'),
    studioRow(
      STUDIO.parentOnlyChild,
      S,
      'Child Only',
      STUDIO.parentOnly,
      1,
      '2026-01-06T00:00:00Z'
    ),
    studioRow(STUDIO.movieStudio, M, 'Film House', null, 1, '2026-01-07T00:00:00Z'),
  ];
  const performers = [
    {
      id: PERFORMER.ada,
      libraryId: M,
      kind: 'performer',
      name: 'Ada Star',
      description: 'Ada bio',
      sceneCount: 3,
      artworkState: 'ready',
      artworkUrl: '',
      parentId: null,
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    },
    {
      id: PERFORMER.bea,
      libraryId: M,
      kind: 'performer',
      name: 'Bea Star',
      description: '',
      sceneCount: 1,
      artworkState: 'ready',
      artworkUrl: '',
      parentId: null,
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    },
  ];
  const rendition = (
    id,
    { height = 1080, sizeBytes = 1_234_567_890, durationMs = 5_400_000, hdrFormat = '' } = {}
  ) => ({
    id,
    position: 0,
    label: 'Original',
    container: 'mp4',
    videoCodec: 'h264',
    audioCodec: 'aac',
    subtitleCodec: '',
    hdrFormat,
    bitDepth: 8,
    width: Math.round((height * 16) / 9),
    height,
    bitrate: 8_000_000,
    durationMs,
    frameRate: '30',
    blob: { id: uuid(7000 + Number(id.slice(-4))), sha256: 'a'.repeat(64), sizeBytes },
    availability: [],
    seekAssets: [],
    timedActions: [],
  });
  const renditions = {
    [SCENE.movieA]: [
      rendition(RENDITION.movieA1),
      rendition(RENDITION.movieA2, { height: 2160, hdrFormat: 'hdr10', durationMs: 5_400_400 }),
    ],
    [SCENE.big2024a]: [rendition(RENDITION.big2024a, { durationMs: 1_800_000 })],
  };
  return { scenes, studios, performers, renditions };
}

const json = (body, status = 200, headers = {}) => Response.json(body, { status, headers });
const problem = (status, code) => json({ error: { code, message: code } }, status);

/** The fake Velvet Core. `state` is mutable; `calls` records every request (method, path, query, headers). */
export function fakeCatalogCore(fixture = catalogFixture(), now = Date.now) {
  const state = {
    ...fixture,
    settings: {
      contentCategory: 'all',
      excludedEntities: { scenes: [], studios: [], performers: [], tags: [] },
    },
    favorites: [], // {sceneId, createdAt}
    studioFavorites: [], // {id, name, createdAt}
    history: [], // ViewingHistoryEntry
    resume: new Map(), // sceneId → {positionMs, durationMs, updatedAt}
    generations: { resume: 3, scene_favorites: 1, 'entity_favorites.studios': 2, history: 5 },
    covers: new Set(
      fixture.scenes.filter((scene) => scene.artworkState === 'ready').map((scene) => scene.id)
    ),
    backdrops: new Set(),
    portraits: new Set([PERFORMER.ada]),
    logos: new Set([STUDIO.big]),
    calls: [],
    failure: null,
  };
  const sceneById = (id) => state.scenes.find((scene) => scene.id === id);
  const all = (params, name) => params.getAll(name);
  const page = (items, params) => {
    const offset = Number(params.get('offset') ?? 0);
    const limit = Number(params.get('limit') ?? 50);
    return items.slice(offset, offset + limit);
  };

  function listScenes(libraryId, params) {
    let rows = state.scenes.filter((scene) => scene.libraryId === libraryId);
    if (params.has('snapshot')) {
      rows = rows.filter(
        (scene) => Date.parse(scene.createdAt) <= Date.parse(params.get('snapshot'))
      );
    }
    for (const id of all(params, 'studioId'))
      rows = rows.filter((scene) => scene.studios.some((s) => s.id === id));
    for (const id of all(params, 'performerId'))
      rows = rows.filter((scene) => scene.performers.some((p) => p.id === id));
    const excluded = (name, key) => {
      const ids = all(params, name);
      if (ids.length)
        rows = rows.filter((scene) => !scene[key].some((entry) => ids.includes(entry.id)));
    };
    excluded('excludeStudioId', 'studios');
    excluded('excludePerformerId', 'performers');
    excluded('excludeTagId', 'tags');
    const excludedScenes = all(params, 'excludeSceneId');
    rows = rows.filter((scene) => !excludedScenes.includes(scene.id));
    const search = params.get('search');
    if (search) {
      const needle = search.toLowerCase();
      rows = rows.filter((scene) =>
        [
          scene.title,
          ...scene.performers.map((p) => p.name),
          ...scene.studios.map((s) => s.name),
          ...scene.tags.map((t) => t.name),
        ].some((value) => value.toLowerCase().includes(needle))
      );
    }
    const sort = params.get('sort') ?? 'created_at';
    const desc = (params.get('direction') ?? 'desc') === 'desc';
    const key = {
      created_at: (s) => s.createdAt,
      title: (s) => s.title.toLowerCase(),
      release_date: (s) => s.releaseDate ?? '',
      duration: (s) => String(s.durationMs).padStart(12, '0'),
      relevance: (s) => s.createdAt,
    }[sort];
    rows = rows
      .slice()
      .sort((a, b) => (key(a) < key(b) ? -1 : key(a) > key(b) ? 1 : a.id < b.id ? -1 : 1));
    if (desc) rows.reverse();
    const items = page(rows, params);
    return json({
      items,
      total: rows.length,
      targets: [],
      nextCursor: null,
      ...(params.has('offset') || params.has('snapshot')
        ? { snapshot: params.get('snapshot') ?? '2026-12-01T00:00:00Z' }
        : {}),
    });
  }

  const graph = (entity) => ({
    entity,
    parent: null,
    children: state.studios.filter((studio) => studio.parentId === entity.id),
    scenes: [],
    markers: [],
    childCount: 0,
    sceneCount: entity.sceneCount,
    markerCount: 0,
    externalAliasCount: 0,
    metadataClaimCount: 0,
    externalAliases: [],
    metadataClaims: [],
  });

  const detail = (scene) => ({
    id: scene.id,
    library: { id: scene.libraryId, name: scene.libraryId === LIB.movies ? 'Movies' : 'Scenes' },
    title: scene.title,
    description: scene.description,
    ...(scene.releaseDate ? { releaseDate: scene.releaseDate } : {}),
    director: scene.id === SCENE.movieA ? 'Dee Rector' : '',
    createdAt: scene.createdAt,
    updatedAt: scene.updatedAt,
    editions: [
      {
        id: uuid(8000 + Number(scene.id.slice(-4))),
        name: 'Default',
        position: 0,
        presentations: [
          {
            id: uuid(8500 + Number(scene.id.slice(-4))),
            position: 0,
            kind: 'flat',
            renditions: state.renditions[scene.id] ?? [],
          },
        ],
      },
    ],
    externalAliases: [],
    artworkState: scene.artworkState,
    artworkUrl: scene.artworkUrl,
    credits:
      scene.id === SCENE.movieA
        ? [
            { role: 'cast', name: 'Ada Star', performerId: PERFORMER.ada },
            { role: 'writer', name: 'Wri Ter' },
          ]
        : [],
  });

  const favoriteItems = () =>
    state.favorites
      .map((favorite) => ({ createdAt: favorite.createdAt, scene: sceneById(favorite.sceneId) }))
      .filter((entry) => entry.scene);

  const checkGeneration = (params, category) => {
    if (!params.has('clearGeneration')) return problem(428, 'clear_generation_required');
    if (Number(params.get('clearGeneration')) !== state.generations[category])
      return problem(409, 'user_data_erased');
    return null;
  };

  const artworkAsset = (kind, id, role) => `${kind}-${role}-${id.slice(-4)}`;
  const hasArtwork = (kind, id, role) =>
    (kind === 'scene' && role === 'cover' && state.covers.has(id)) ||
    (kind === 'scene' && role === 'backdrop' && state.backdrops.has(id)) ||
    (kind === 'performer' && role === 'portrait' && state.portraits.has(id)) ||
    (kind === 'studio' && role === 'logo' && state.logos.has(id));

  const fetchImpl = vi.fn(async (url, init = {}) => {
    const target = new URL(String(url));
    const method = init.method ?? 'GET';
    const params = target.searchParams;
    const path = target.pathname;
    state.calls.push({
      method,
      path,
      query: Object.fromEntries(params),
      params: new URLSearchParams(params),
      headers: new Headers(init.headers),
      body: init.body ? JSON.parse(init.body) : undefined,
    });
    if (state.failure === 'throw') throw new TypeError('fetch failed');
    if (typeof state.failure === 'number') return problem(state.failure, 'internal_error');
    let match;

    if (method === 'GET' && path === '/api/v1/libraries') {
      return json({
        items: [
          {
            id: LIB.movies,
            name: 'Movies',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
          {
            id: LIB.scenes,
            name: 'Scenes',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
          {
            id: LIB.vr,
            name: 'VR',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
        ],
        nextCursor: null,
      });
    }
    if ((match = /^\/api\/v1\/libraries\/([^/]+)\/scenes$/.exec(path)) && method === 'GET')
      return listScenes(match[1], params);
    if (method === 'GET' && path === '/api/v1/scenes/summaries') {
      const ids = params.get('ids').split(',');
      return json({
        items: ids
          .map((id) => sceneById(id))
          .filter(Boolean)
          .map((scene) => ({ requestedId: scene.id, scene })),
      });
    }
    if ((match = /^\/api\/v1\/scenes\/([^/]+)$/.exec(path)) && method === 'GET') {
      const scene = sceneById(match[1]);
      return scene ? json(detail(scene)) : problem(404, 'scene_not_found');
    }
    if (
      (match = /^\/api\/v1\/libraries\/([^/]+)\/entity-directory$/.exec(path)) &&
      method === 'GET'
    ) {
      if (params.get('kind') !== 'studio') return problem(400, 'invalid_request');
      const rows = state.studios.filter((studio) => studio.libraryId === match[1]);
      const limit = Number(params.get('limit') ?? rows.length);
      const start = params.has('cursor') ? Number(params.get('cursor')) : 0;
      const items = rows.slice(start, start + limit);
      return json({
        items,
        total: rows.length,
        ...(start + limit < rows.length ? { nextCursor: String(start + limit) } : {}),
      });
    }
    if ((match = /^\/api\/v1\/entities\/([^/]+)$/.exec(path)) && method === 'GET') {
      const entity = [...state.studios, ...state.performers].find((row) => row.id === match[1]);
      return entity ? json(graph(entity)) : problem(404, 'entity_not_found');
    }
    if (method === 'GET' && path === '/api/v1/user-settings/visual') {
      return json({ value: state.settings, updatedAt: '2026-11-30T00:00:00Z' });
    }
    if (method === 'GET' && path === '/api/v1/user-data')
      return json({ clearGenerations: state.generations });
    if (method === 'GET' && path === '/api/v1/favorites')
      return json({ items: favoriteItems(), nextCursor: null });
    if ((match = /^\/api\/v1\/libraries\/([^/]+)\/favorites$/.exec(path)) && method === 'GET') {
      return json({
        items: favoriteItems().filter((entry) => entry.scene.libraryId === match[1]),
        nextCursor: null,
      });
    }
    if (method === 'GET' && path === '/api/v1/favorites/studios') {
      return json({ items: state.studioFavorites.map((entry) => ({ ...entry })) });
    }
    if ((match = /^\/api\/v1\/favorites\/studios\/([^/]+)$/.exec(path))) {
      const refused = checkGeneration(params, 'entity_favorites.studios');
      if (refused) return refused;
      state.studioFavorites = state.studioFavorites.filter((entry) => entry.id !== match[1]);
      if (method === 'PUT')
        state.studioFavorites.push({
          id: match[1],
          name: JSON.parse(init.body).name,
          createdAt: '2026-11-30T12:00:00Z',
        });
      return new Response(null, { status: 204 });
    }
    if ((match = /^\/api\/v1\/libraries\/([^/]+)\/scenes\/([^/]+)\/favorite$/.exec(path))) {
      const refused = checkGeneration(params, 'scene_favorites');
      if (refused) return refused;
      if (!sceneById(match[2])) return problem(404, 'scene_not_found');
      state.favorites = state.favorites.filter((entry) => entry.sceneId !== match[2]);
      if (method === 'PUT')
        state.favorites.unshift({ sceneId: match[2], createdAt: '2026-11-30T13:00:00Z' });
      return new Response(null, { status: 204 });
    }
    if (method === 'GET' && path === '/api/v1/history')
      return json({ items: state.history.map((entry) => ({ ...entry })) });
    if ((match = /^\/api\/v1\/history\/([^/]+)$/.exec(path)) && method === 'PUT') {
      const refused = checkGeneration(params, 'history');
      if (refused) return refused;
      const body = JSON.parse(init.body);
      const existing = state.history.find((entry) => entry.sceneId === match[1]);
      const entry = existing ?? { sceneId: match[1], playCount: 0, watchedSeconds: 0 };
      entry.playCount += body.plays;
      entry.watchedSeconds = Math.max(entry.watchedSeconds, body.watchedSeconds);
      entry.durationSeconds = body.durationSeconds;
      entry.viewedAt = new Date(now()).toISOString();
      if (!existing) state.history.unshift(entry);
      return new Response(null, { status: 204 });
    }
    if (
      method === 'GET' &&
      (path === '/api/v1/continue' ||
        (match = /^\/api\/v1\/libraries\/([^/]+)\/continue$/.exec(path)))
    ) {
      const library = match?.[1];
      const items = [...state.resume.entries()]
        .map(([sceneId, resume]) => ({ ...resume, scene: sceneById(sceneId) }))
        .filter((entry) => entry.scene && (!library || entry.scene.libraryId === library));
      return json({ items, nextCursor: null });
    }
    if ((match = /^\/api\/v1\/libraries\/([^/]+)\/scenes\/([^/]+)\/resume$/.exec(path))) {
      if (method === 'GET') {
        const resume = state.resume.get(match[2]);
        return resume ? json(resume) : problem(404, 'resume_not_found');
      }
      const refused = checkGeneration(params, 'resume');
      if (refused) return refused;
      if (method === 'DELETE') {
        if (!state.resume.has(match[2])) return problem(404, 'resume_not_found');
        state.resume.delete(match[2]);
        return new Response(null, { status: 204 });
      }
    }
    if (
      (match =
        /^\/api\/v1\/libraries\/([^/]+)\/artwork\/(scene|performer|studio)\/([^/]+)\/([a-z]+)$/.exec(
          path
        )) &&
      method === 'GET'
    ) {
      const [, libraryId, kind, id, role] = match;
      if (!hasArtwork(kind, id, role)) return problem(404, 'artwork_not_found');
      return json({
        libraryId,
        targetKind: kind,
        targetId: id,
        role,
        assetId: artworkAsset(kind, id, role),
        recipeVersion: 'v1',
        status: 'ready',
        url: `/api/v1/libraries/${libraryId}/generated-assets/${artworkAsset(kind, id, role)}/content`,
        createdAt: '2026-11-30T09:00:00Z',
        updatedAt: '2026-11-30T09:00:00Z',
      });
    }
    if (
      (match = /^\/api\/v1\/libraries\/[^/]+\/generated-assets\/([^/]+)\/content$/.exec(path)) &&
      method === 'GET'
    ) {
      const bytes = Buffer.from(`image:${match[1]}`);
      return new Response(bytes, {
        status: 200,
        headers: { 'content-type': 'image/jpeg', 'content-length': String(bytes.length) },
      });
    }
    return problem(404, 'not_found');
  });
  return { state, fetchImpl };
}

const servers = [];

export async function closeCatalogServers() {
  await Promise.all(
    servers.splice(0).map(
      (server) =>
        new Promise((resolve) => {
          server.closeAllConnections();
          server.close(resolve);
        })
    )
  );
}

/** The catalog on a fresh server with a fake Core: `{ as, request, core, store, clock, ids, logger }`. */
export async function startCatalog({ fixture, libraries } = {}) {
  const clock = fakeClock(Date.parse('2026-12-01T12:00:00Z'));
  const store = fakeStore(clock);
  // ids.js needs the gateway store's incr.
  store.incr = async (key) => {
    const entry = store.data.get(key);
    const next = (entry ? Number(entry.raw) : 0) + 1;
    store.data.set(key, { raw: String(next), expiresAt: null });
    return next;
  };
  const core = fakeCatalogCore(fixture ?? catalogFixture(), clock.now);
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const userCore = createUserCoreClient({
    baseUrl: CORE,
    protocolServiceToken: PROTOCOL_TOKEN,
    fetchImpl: core.fetchImpl,
  });
  const serviceCore = createCoreClient({
    baseUrl: CORE,
    serviceToken: SERVICE_TOKEN,
    fetchImpl: core.fetchImpl,
  });
  const ids = createIdMap({ store });
  const requireSiloUser = (req, res, next) => {
    if (req.headers.authorization !== `Bearer ${USER_TOKEN}`)
      return sendProblem(res, 401, 'unauthenticated');
    const credential = { username: 'ada', code: 'app-password-code' };
    req.siloUser = {
      identity: {
        subject: 'ak-sub-1',
        issuer: 'https://auth.test/',
        accountDigest: 'a'.repeat(64),
        username: 'ada',
      },
      credential,
      core: userCore.forCredential(credential),
    };
    return next();
  };
  const router = Router();
  registerImageRoute(router, {
    core: serviceCore,
    rateLimiter: (req, res, next) => next(),
    posterKey: POSTER_KEY,
    now: clock.now,
    logger,
  });
  registerCatalogRoutes(router, {
    requireSiloUser,
    ids,
    libraries: libraries ?? { movieLibraryIds: [LIB.movies], vrLibraryIds: [LIB.vr] },
    posterKey: POSTER_KEY,
    store,
    rateLimiter: (req, res, next) => next(),
    logger,
    now: clock.now,
  });
  router.use((req, res) => sendProblem(res, 404, 'not_found'));
  const app = express();
  app.use(router);
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();

  const request = (method, path, { headers = {}, body } = {}) =>
    new Promise((resolve, reject) => {
      const payload =
        body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
      const req = http.request(
        {
          host: '127.0.0.1',
          port,
          method,
          path,
          agent: false,
          headers: {
            ...(payload === undefined ? {} : { 'content-type': 'application/json' }),
            ...headers,
          },
        },
        (res) => {
          const chunks = [];
          res.on('data', (chunk) => chunks.push(chunk));
          res.on('error', reject);
          res.on('end', () => {
            const raw = Buffer.concat(chunks);
            let parsed;
            try {
              parsed = JSON.parse(raw.toString('utf8'));
            } catch {
              parsed = undefined;
            }
            resolve({ status: res.statusCode, headers: res.headers, raw, json: parsed });
          });
        }
      );
      req.on('error', reject);
      if (payload !== undefined) req.write(payload);
      req.end();
    });
  const as = (method, path, options = {}) =>
    request(method, path, {
      ...options,
      headers: { authorization: `Bearer ${USER_TOKEN}`, ...options.headers },
    });
  return { request, as, core, store, clock, ids, logger };
}

export const jsonType = (value) =>
  value === null
    ? 'null'
    : Array.isArray(value)
      ? 'array'
      : Number.isInteger(value)
        ? 'integer'
        : typeof value;

/** Asserts members and their JSON types (`integer`, `number`, `string`, `boolean`, `array`, `object`). */
export function expectShape(expect, object, shape, label = '') {
  for (const [key, type] of Object.entries(shape)) {
    const actual = jsonType(object?.[key]);
    const ok = type === 'number' ? actual === 'number' || actual === 'integer' : actual === type;
    expect(
      ok,
      `${label}${key}: expected ${type}, got ${actual} (${JSON.stringify(object?.[key])})`
    ).toBe(true);
  }
}

export const scenesCalls = (core, libraryId) =>
  core.state.calls.filter(
    (call) => call.method === 'GET' && call.path === `/api/v1/libraries/${libraryId}/scenes`
  );
