// @vitest-environment node
import { afterEach, describe, expect, it } from 'vitest';

import { createFileIndex } from '../fileIndex.js';
import { contentIds } from '../ids.js';
import {
  INSTANT,
  LIB,
  PERFORMER,
  PROTOCOL_TOKEN,
  RENDITION,
  SCENE,
  SERVICE_TOKEN,
  STUDIO,
  TAG,
  closeCatalogServers,
  expectShape,
  jsonType,
  scenesCalls,
  startCatalog,
} from './helpers/catalogFacade.js';

// The Silo client catalog (catalog.js) against a fake Velvet Core: every member Silo's Apple and Android decoders
// require, with its JSON type (docs/bloem/silo-client-api-survey.md), id round-trips, cursor rules, unpaged
// hierarchy reads, signed images and problem answers.

afterEach(closeCatalogServers);

const CARD = {
  content_id: 'string',
  type: 'string',
  title: 'string',
  genres: 'array',
  keywords: 'array',
  status: 'string',
};
const USER_STATE = { played: 'boolean', is_favorite: 'boolean', in_watchlist: 'boolean' };
const SECTION = {
  id: 'string',
  section_type: 'string',
  title: 'string',
  featured: 'boolean',
  item_limit: 'integer',
  total_count: 'integer',
  is_custom: 'boolean',
  customized: 'boolean',
  items: 'array',
};
const CATALOG_PAGE = {
  items: 'array',
  page: 'object',
  total: 'integer',
  total_exact: 'boolean',
  window_cursor: 'string',
};
const ROLLUP = {
  played: 'boolean',
  watched_count: 'integer',
  unplayed_count: 'integer',
  in_progress_count: 'integer',
};
const FILE_VERSION = {
  file_id: 'string',
  resolution: 'string',
  codec_video: 'string',
  codec_audio: 'string',
  container: 'string',
  file_size: 'integer',
  duration: 'integer',
  bitrate: 'integer',
  hdr: 'boolean',
  added_at: 'string',
};
const WATCH_VERSION = { ...FILE_VERSION, duration_seconds: 'integer', marker_segments: 'array' };
delete WATCH_VERSION.duration;

function expectCard(card, label = '') {
  expectShape(expect, card, CARD, `${label}${card?.content_id} `);
  if (card.user_state) expectShape(expect, card.user_state, USER_STATE, `${label}user_state `);
  for (const key of ['year', 'runtime', 'season_number', 'episode_number']) {
    if (key in card) expect(jsonType(card[key]), `${label}${key}`).toBe('integer');
  }
  for (const key of ['added_at', 'progress_updated_at'])
    if (key in card) expect(card[key]).toMatch(INSTANT);
  for (const key of ['poster_url', 'backdrop_url', 'logo_url']) {
    if (key in card)
      expect(card[key]).toMatch(/^\/api\/bloem\/silo\/image\/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/);
  }
}

function expectPage(body) {
  expectShape(expect, body, CATALOG_PAGE, 'page ');
  expect(jsonType(body.page.has_more)).toBe('boolean');
  if (body.page.has_more) {
    expect(typeof body.page.next_cursor).toBe('string');
    expect(body.page.next_cursor.length).toBeGreaterThan(0);
  } else {
    expect(body.page.next_cursor ?? '').toBe('');
  }
  body.items.forEach((card) => expectCard(card));
}

function expectProblem(res, status, code) {
  expect(res.status).toBe(status);
  expect(res.headers['content-type']).toMatch(/^application\/problem\+json/);
  expectShape(
    expect,
    res.json,
    { type: 'string', title: 'string', status: 'integer', detail: 'string' },
    'problem '
  );
  expect(res.json.type.endsWith(`/${code}`)).toBe(true);
  expect(res.json.status).toBe(status);
}

/** Every page of a catalog walk; asserts cursors never repeat. */
async function walk(ctx, path) {
  const pages = [];
  const seen = new Set();
  let cursor = '';
  for (let i = 0; i < 20; i += 1) {
    const res = await ctx.as(
      'GET',
      `${path}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`
    );
    expect(res.status).toBe(200);
    expectPage(res.json);
    pages.push(res.json);
    if (!res.json.page.has_more) break;
    cursor = res.json.page.next_cursor;
    expect(seen.has(cursor)).toBe(false);
    seen.add(cursor);
  }
  return pages;
}

async function libraryDecimal(ctx, uuid) {
  return ctx.ids.toDecimal('library', uuid);
}

describe('Silo client catalog: auth and errors', () => {
  it('test_catalog_requires_user', async () => {
    const ctx = await startCatalog();
    expectProblem(await ctx.request('GET', '/api/v2/home/sections'), 401, 'unauthenticated');
    expect(ctx.core.state.calls).toHaveLength(0);
  });

  it('test_unknown_ids_are_problem_404', async () => {
    const ctx = await startCatalog();
    for (const path of [
      '/api/v2/catalog/items/not-an-id',
      `/api/v2/catalog/items/${contentIds.movie('00000000-0000-4000-8000-00000000dead')}`,
      `/api/v2/catalog/items/${contentIds.series('00000000-0000-4000-8000-00000000dead')}`,
      `/api/v2/catalog/series/${contentIds.series(STUDIO.big)}/seasons/1999/episodes`,
      `/api/v2/catalog/series/${contentIds.movie(SCENE.movieA)}/seasons`,
      '/api/v2/catalog/people/999',
      '/api/v2/catalog/people/abc',
      '/api/v2/watch/nope',
      `/api/v2/watch/${contentIds.series(STUDIO.big)}`,
      '/api/v2/catalog?library_id=99',
      '/api/v2/home/sections/unknown/items',
      '/api/v2/library/99/sections',
      `/api/v2/favorites/${contentIds.movie(SCENE.movieA)}`,
      `/api/v2/watchlist/${contentIds.movie(SCENE.movieA)}`,
    ]) {
      expectProblem(await ctx.as('GET', path), 404, 'not_found');
    }
  });

  it('test_core_outage_is_problem_503', async () => {
    const ctx = await startCatalog();
    ctx.core.state.failure = 'throw';
    const res = await ctx.as('GET', '/api/v2/home/sections');
    expectProblem(res, 503, 'service_unavailable');
    expect(ctx.logger.error).toHaveBeenCalled();
  });

  it('test_core_calls_are_made_as_the_user', async () => {
    const ctx = await startCatalog();
    await ctx.as('GET', '/api/v2/home/sections');
    const userCalls = ctx.core.state.calls.filter((call) => !call.path.includes('/artwork/'));
    expect(userCalls.length).toBeGreaterThan(0);
    for (const call of userCalls) {
      expect(call.headers.get('authorization')).toBe(`Bearer ${PROTOCOL_TOKEN}`);
      expect(call.headers.get('velvet-device-credential')).toBe(
        Buffer.from('ada:app-password-code').toString('base64')
      );
    }
  });
});

describe('Silo client catalog: home and library sections', () => {
  it('test_home_sections_continue_and_recently_added', async () => {
    const ctx = await startCatalog();
    ctx.core.state.resume.set(SCENE.movieA, {
      positionMs: 600_500,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00.5Z',
    });
    ctx.core.state.resume.set(SCENE.sub2024, {
      positionMs: 60_000,
      durationMs: 1_800_000,
      updatedAt: '2026-11-30T21:00:00Z',
    });
    const res = await ctx.as('GET', '/api/v2/home/sections?image_size=medium');
    expect(res.status).toBe(200);
    const { sections } = res.json;
    expect(new Set(sections.map((section) => section.id)).size).toBe(sections.length);
    for (const section of sections) {
      expectShape(expect, section, SECTION, `${section.id} `);
      expect(section.items.length).toBeGreaterThan(0);
      section.items.forEach((card) => expectCard(card, `${section.id} `));
    }

    const cont = sections.find((section) => section.section_type === 'continue_watching');
    expect(cont.id).toBe('continue_watching');
    const movie = cont.items.find((card) => card.content_id === contentIds.movie(SCENE.movieA));
    expect(movie).toMatchObject({ type: 'movie', position_seconds: 600.5, duration_seconds: 5400 });
    expect(movie.progress_updated_at).toBe('2026-11-30T20:00:00.500Z');
    const episode = cont.items.find(
      (card) => card.content_id === contentIds.episode(SCENE.sub2024)
    );
    // A subsidiary's scene is an episode of its top studio, in the season of its release year.
    expect(episode).toMatchObject({
      type: 'episode',
      series_id: contentIds.series(STUDIO.big),
      series_title: 'Big Studio',
      season_number: 2024,
      position_seconds: 60,
    });

    const recent = sections.filter((section) => section.section_type === 'recently_added');
    expect(recent.map((section) => section.title)).toEqual([
      'Recently Added in Movies',
      'Recently Added in Scenes',
      'Recently Added in VR',
    ]);
    const movieDecimal = await libraryDecimal(ctx, LIB.movies);
    expect(recent[0].id).toBe(`recently-added-${movieDecimal}`);
    expect(recent[0].items.every((card) => card.type === 'movie')).toBe(true);
    expect(recent[0].items[0].content_id).toBe(contentIds.movie(SCENE.movieE)); // newest first
    expect(recent[0].items[0].added_at).toBe('2026-11-05T10:00:00.123Z');
    const scenes = recent[1].items;
    expect(
      scenes.find((card) => card.content_id === contentIds.episode(SCENE.subsub2023))
    ).toMatchObject({
      series_id: contentIds.series(STUDIO.big),
      season_number: 2023,
    });
    // A scene without a studio is a movie; one without a release date is season 0.
    expect(scenes.find((card) => card.title === 'Loose Scene').content_id).toBe(
      contentIds.movie(SCENE.noStudio)
    );
    expect(scenes.find((card) => card.title === 'Big Undated')).toMatchObject({ season_number: 0 });
    expect(scenes.find((card) => card.title === 'Big Undated').year).toBeUndefined();
    const call = scenesCalls(ctx.core, LIB.scenes).at(-1);
    expect(call.query).toMatchObject({ sort: 'created_at', direction: 'desc', limit: '20' });
  });

  it('test_home_applies_visual_settings', async () => {
    const ctx = await startCatalog();
    ctx.core.state.settings = {
      contentCategory: 'straight',
      excludedEntities: {
        scenes: [{ id: SCENE.movieB, name: 'Bravo' }],
        studios: [{ id: STUDIO.sub, name: 'Sub' }],
        performers: [{ id: PERFORMER.bea, name: 'Bea' }],
        tags: [
          { id: TAG.blocked, name: 'Blocked' },
          { id: 'not-a-uuid', name: 'x' },
        ],
      },
    };
    ctx.core.state.resume.set(SCENE.movieA, {
      positionMs: 1000,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    ctx.core.state.resume.set(SCENE.movieD, {
      positionMs: 1000,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    const res = await ctx.as('GET', '/api/v2/home/sections');
    const call = scenesCalls(ctx.core, LIB.scenes).at(-1);
    expect(call.query.category).toBe('straight');
    expect(call.params.getAll('excludeSceneId')).toEqual([SCENE.movieB]);
    expect(call.params.getAll('excludeStudioId')).toEqual([STUDIO.sub]);
    expect(call.params.getAll('excludePerformerId')).toEqual([PERFORMER.bea]);
    expect(call.params.getAll('excludeTagId')).toEqual([TAG.blocked]);
    // Continue watching drops a scene with a blocked performer (Core cannot filter that list).
    const cont = res.json.sections.find((section) => section.id === 'continue_watching');
    expect(cont.items.map((card) => card.content_id)).toEqual([contentIds.movie(SCENE.movieD)]);
    const recentScenes = res.json.sections.find(
      (section) => section.title === 'Recently Added in Scenes'
    );
    expect(
      recentScenes.items.some((card) => card.title === 'Sub One' || card.title === 'Blocked Scene')
    ).toBe(false);
  });

  it('test_section_items_and_library_sections', async () => {
    const ctx = await startCatalog();
    // Set before the first read: the personal state is cached for 30 s.
    ctx.core.state.favorites = [{ sceneId: SCENE.big2024a, createdAt: '2026-11-29T00:00:00Z' }];
    const scenesDecimal = await libraryDecimal(ctx, LIB.scenes);
    const one = await ctx.as('GET', `/api/v2/home/sections/recently-added-${scenesDecimal}/items`);
    expect(one.status).toBe(200);
    expectShape(expect, one.json, SECTION);
    expect(one.json.item_limit).toBe(50);

    const landing = await ctx.as('GET', `/api/v2/library/${scenesDecimal}/sections`);
    expect(landing.status).toBe(200);
    const types = landing.json.sections.map((section) => section.section_type);
    expect(types).toEqual(['recently_added', 'popular', 'favorites']);
    landing.json.sections.forEach((section) => expectShape(expect, section, SECTION));
    const studios = landing.json.sections[1];
    // Top studios by every scene below them; empty ones are left out; subsidiaries are not series.
    expect(studios.items.map((card) => card.title)).toEqual(['Big Studio', 'Parent Only']);
    studios.items.forEach((card) => expect(card.type).toBe('series'));
    expect(landing.json.sections[2].items[0].content_id).toBe(contentIds.episode(SCENE.big2024a));
    expect(landing.json.sections[2].items[0].user_state.is_favorite).toBe(true);

    const asCatalog = await ctx.as(
      'GET',
      `/api/v2/catalog?source=section&section_id=${studios.id}&limit=1`
    );
    expectPage(asCatalog.json);
    expect(asCatalog.json).toMatchObject({ total: 2, page: { has_more: true } });
    expect(asCatalog.json.items[0].title).toBe('Big Studio');

    const rowId = studios.id;
    const row = await ctx.as('GET', `/api/v2/library/${scenesDecimal}/sections/${rowId}/items`);
    expect(row.status).toBe(200);
    expect(row.json.id).toBe(rowId);

    const moviesDecimal = await libraryDecimal(ctx, LIB.movies);
    const movies = await ctx.as('GET', `/api/v2/library/${moviesDecimal}/sections`);
    expect(movies.json.sections.map((section) => section.section_type)).toEqual(['recently_added']);
  });

  it('test_dismiss_continue_watching_deletes_resume', async () => {
    const ctx = await startCatalog();
    ctx.core.state.resume.set(SCENE.movieA, {
      positionMs: 1000,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    const res = await ctx.as(
      'PUT',
      `/api/v2/home/dismissals/continue_watching/${contentIds.movie(SCENE.movieA)}`
    );
    expect(res.status).toBe(204);
    expect(ctx.core.state.resume.has(SCENE.movieA)).toBe(false);
    const del = ctx.core.state.calls.find(
      (call) => call.method === 'DELETE' && call.path.endsWith('/resume')
    );
    expect(del.query.clearGeneration).toBe('3');
    expect(
      (await ctx.as('PUT', `/api/v2/home/dismissals/next_up/${contentIds.movie(SCENE.movieB)}`))
        .status
    ).toBe(204);
  });
});

describe('Silo client catalog: browse and search', () => {
  it('test_movie_library_pages_by_offset_and_snapshot', async () => {
    const ctx = await startCatalog();
    const lib = await libraryDecimal(ctx, LIB.movies);
    const pages = await walk(
      ctx,
      `/api/v2/catalog?source=query&library_id=${lib}&limit=2&sort=title&match=all&skip_total=false`
    );
    expect(pages).toHaveLength(3);
    const titles = pages.flatMap((page) => page.items.map((card) => card.title));
    expect(titles).toEqual([
      'Alpha Movie',
      'Bravo Movie',
      'Charlie Movie',
      'Delta Movie',
      'Echo Movie',
    ]);
    for (const page of pages) {
      expect(page.total).toBe(5);
      expect(page.total_exact).toBe(true);
      expect(page.effective_sort).toEqual({ field: 'title', order: 'asc' });
    }
    // Core reads: one per page, offsets 0, 2, 4, all with the first page's snapshot.
    const calls = scenesCalls(ctx.core, LIB.movies);
    expect(calls.map((call) => call.query.offset)).toEqual(['0', '2', '4']);
    expect(new Set(calls.map((call) => call.query.snapshot)).size).toBe(1);
    expect(calls[0].query).toMatchObject({ sort: 'title', direction: 'asc', limit: '2' });
    // A cover-less scene has no poster.
    const charlie = pages[1].items.find((card) => card.title === 'Charlie Movie');
    expect(charlie.poster_url).toBeUndefined();
    expect(pages[0].items[0]).toMatchObject({
      year: 2021,
      runtime: 90,
      genres: ['Blonde'],
      studios: ['Film House'],
    });
  });

  it('test_sort_mapping_and_window_seek', async () => {
    const ctx = await startCatalog();
    const lib = await libraryDecimal(ctx, LIB.movies);
    for (const [sort, core] of [
      ['-year', { sort: 'release_date', direction: 'desc' }],
      ['added_at', { sort: 'created_at', direction: 'asc' }],
      ['-runtime', { sort: 'duration', direction: 'desc' }],
      ['rating_imdb', { sort: 'created_at', direction: 'desc' }],
      ['', { sort: 'created_at', direction: 'desc' }],
    ]) {
      const res = await ctx.as(
        'GET',
        `/api/v2/catalog?library_id=${lib}&limit=1${sort ? `&sort=${sort}` : ''}`
      );
      expect(res.status).toBe(200);
      expect(scenesCalls(ctx.core, LIB.movies).at(-1).query).toMatchObject(core);
    }
    const first = await ctx.as('GET', `/api/v2/catalog?library_id=${lib}&limit=2&sort=title`);
    const jump = await ctx.as(
      'GET',
      `/api/v2/catalog?library_id=${lib}&limit=2&sort=title&seek=3&cursor=${first.json.window_cursor}`
    );
    expect(jump.json.items.map((card) => card.title)).toEqual(['Delta Movie', 'Echo Movie']);
    expect(jump.json.page).toEqual({ has_more: false });
  });

  it('test_scene_library_lists_top_studios_as_series', async () => {
    const ctx = await startCatalog();
    const lib = await libraryDecimal(ctx, LIB.scenes);
    const [page] = await walk(ctx, `/api/v2/catalog?library_id=${lib}&limit=50`);
    expect(page.items.map((card) => card.title)).toEqual(['Big Studio', 'Parent Only']);
    expect(page.total).toBe(2);
    expect(page.effective_sort).toEqual({ field: 'title', order: 'asc' });
    const big = page.items[0];
    expect(big).toMatchObject({
      content_id: contentIds.series(STUDIO.big),
      type: 'series',
      overview: 'Big Studio makes scenes.',
    });
    expect(big.poster_url).toBe(big.logo_url);
    // No scene list read: the studio tree is read once and cached.
    expect(scenesCalls(ctx.core, LIB.scenes)).toHaveLength(0);
    await ctx.as('GET', `/api/v2/catalog?library_id=${lib}&limit=50&type=series&sort=-title`);
    const directory = ctx.core.state.calls.filter((call) =>
      call.path.endsWith('/entity-directory')
    );
    expect(directory).toHaveLength(1);
    expect(directory[0].query).toMatchObject({ kind: 'studio', limit: '500' });

    const desc = await ctx.as(
      'GET',
      `/api/v2/catalog?library_id=${lib}&limit=1&type=series&sort=-title`
    );
    expect(desc.json.items[0].title).toBe('Parent Only');
    expect(desc.json.page.has_more).toBe(true);
    const next = await ctx.as(
      'GET',
      `/api/v2/catalog?library_id=${lib}&limit=1&type=series&sort=-title&cursor=${desc.json.page.next_cursor}`
    );
    expect(next.json.items[0].title).toBe('Big Studio');
    expect(next.json.page).toEqual({ has_more: false });
  });

  it('test_search_spans_libraries_with_relevance', async () => {
    const ctx = await startCatalog();
    const pages = await walk(ctx, '/api/v2/catalog?source=query&q=big&limit=3');
    const items = pages.flatMap((page) => page.items);
    // The matching studio first, then its scenes (episodes) by relevance.
    expect(items[0]).toMatchObject({ type: 'series', title: 'Big Studio' });
    expect(items.slice(1).every((card) => card.type === 'episode')).toBe(true);
    expect(items.map((card) => card.content_id)).toContain(contentIds.episode(SCENE.big2024a));
    expect(pages[0].total).toBe(items.length);
    const search = scenesCalls(ctx.core, LIB.scenes).filter((call) => call.query.search === 'big');
    expect(search.length).toBeGreaterThan(0);
    expect(search[0].query).toMatchObject({ sort: 'relevance', direction: 'desc' });

    const movies = await ctx.as('GET', '/api/v2/catalog?q=Ada&type=movie&limit=10');
    expect(movies.json.items.map((card) => card.content_id)).toEqual([
      contentIds.movie(SCENE.movieA),
    ]);
    const series = await ctx.as('GET', '/api/v2/catalog?q=parent&type=series&limit=10');
    expect(series.json.items.map((card) => card.title)).toEqual(['Parent Only']);
    const books = await ctx.as('GET', '/api/v2/catalog?q=big&type=audiobook');
    expect(books.json).toMatchObject({ items: [], total: 0, page: { has_more: false } });
  });

  it('test_catalog_query_post_is_lenient', async () => {
    const ctx = await startCatalog();
    const lib = await libraryDecimal(ctx, LIB.movies);
    const res = await ctx.as('POST', '/api/v2/catalog/query?image_size=small', {
      body: {
        source: 'query',
        library_id: lib,
        sort: 'year',
        order: 'desc',
        limit: 2,
        match: 'all',
        skip_total: false,
        groups: [{ match: 'any', rules: [{ field: 'genre', op: 'contains', value: 'Blonde' }] }],
        unknown_member: true,
      },
    });
    expect(res.status).toBe(200);
    expectPage(res.json);
    expect(res.json.items.map((card) => card.title)).toEqual(['Alpha Movie', 'Bravo Movie']);
    const next = await ctx.as('POST', '/api/v2/catalog/query', {
      body: {
        source: 'query',
        library_id: lib,
        sort: 'year',
        order: 'desc',
        limit: 2,
        cursor: res.json.page.next_cursor,
      },
    });
    expect(next.json.items.map((card) => card.title)).toEqual(['Delta Movie', 'Echo Movie']);
    expect(
      (await ctx.as('GET', '/api/v2/catalog?source=library_collection&collection_id=1')).json.items
    ).toEqual([]);
    expect(
      (
        await ctx.as(
          'GET',
          `/api/v2/catalog?library_id=${lib}&groups=${encodeURIComponent('[{"bad"')}&limit=999`
        )
      ).status
    ).toBe(200);
  });

  it('test_bad_cursor_is_invalid_cursor', async () => {
    const ctx = await startCatalog();
    const lib = await libraryDecimal(ctx, LIB.movies);
    expectProblem(
      await ctx.as('GET', `/api/v2/catalog?library_id=${lib}&cursor=garbage!`),
      400,
      'invalid_cursor'
    );
    const other = Buffer.from(
      JSON.stringify({ v: 1, s: '2026-12-01T00:00:00Z', i: 0, o: 1, t: [1, 2, 3] })
    ).toString('base64url');
    expectProblem(
      await ctx.as('GET', `/api/v2/catalog?library_id=${lib}&cursor=${other}`),
      400,
      'invalid_cursor'
    );
  });

  it('test_filters_minimal_answer', async () => {
    const ctx = await startCatalog();
    const res = await ctx.as('GET', '/api/v2/catalog/filters?library_id=1&skip_technical=true');
    expect(res.status).toBe(200);
    for (const key of [
      'authors',
      'content_ratings',
      'countries',
      'genres',
      'narrators',
      'networks',
      'original_languages',
      'series',
      'studios',
    ]) {
      expect(res.json[key]).toEqual([]);
    }
  });
});

describe('Silo client catalog: detail', () => {
  it('test_movie_detail_has_every_required_member', async () => {
    const ctx = await startCatalog();
    const id = contentIds.movie(SCENE.movieA);
    ctx.core.state.resume.set(SCENE.movieA, {
      positionMs: 120_000,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    const res = await ctx.as('GET', `/api/v2/catalog/items/${id}?image_size=large`);
    expect(res.status).toBe(200);
    const item = res.json;
    expectShape(expect, item, {
      content_id: 'string',
      type: 'string',
      title: 'string',
      status: 'string',
      genres: 'array',
      keywords: 'array',
      cast: 'array',
      crew: 'array',
      versions: 'array',
      subtitles: 'array',
      overview: 'string',
      year: 'integer',
      runtime: 'integer',
      added_at: 'string',
      user_state: 'object',
      user_data: 'object',
    });
    expect(item).toMatchObject({
      content_id: id,
      type: 'movie',
      title: 'Alpha Movie',
      year: 2021,
      runtime: 90,
      genres: ['Blonde'],
    });
    expect(item.added_at).toMatch(INSTANT);
    expectShape(expect, item.user_state, USER_STATE);
    expectShape(expect, item.user_data, ROLLUP);
    expect(item.user_data.in_progress_count).toBe(1);
    expect(item.position_seconds).toBe(120);
    expect(item.crew).toEqual([
      { name: 'Dee Rector', job: 'Director' },
      { name: 'Wri Ter', job: 'Writer' },
    ]);
    expect(item.cast.map((credit) => credit.name)).toEqual(['Ada Star', 'Bea Star']);
    item.cast.forEach((credit, index) => {
      expectShape(expect, credit, {
        name: 'string',
        character: 'string',
        order: 'integer',
        person_id: 'string',
        photo_url: 'string',
      });
      expect(credit.order).toBe(index);
      expect(credit.person_id).toMatch(/^[1-9][0-9]*$/);
    });
    expect(item.versions).toHaveLength(2);
    item.versions.forEach((version) => {
      expectShape(expect, version, FILE_VERSION, 'version ');
      expect(version.file_id).toMatch(/^[1-9][0-9]*$/);
      expect(version.added_at).toMatch(INSTANT);
    });
    expect(item.versions[0]).toMatchObject({
      resolution: '1080p',
      codec_video: 'h264',
      codec_audio: 'aac',
      container: 'mp4',
      file_size: 1_234_567_890,
      duration: 5400,
      bitrate: 8_000_000,
      hdr: false,
    });
    expect(item.versions[1]).toMatchObject({ resolution: '2160p', hdr: true, duration: 5400 });
    // File ids come from the file index, so playback start finds the rendition's scene and library.
    const files = createFileIndex({ store: ctx.store, ids: ctx.ids });
    expect(await files.resolve(item.versions[0].file_id)).toEqual({
      fileId: item.versions[0].file_id,
      renditionId: RENDITION.movieA1,
      sceneId: SCENE.movieA,
      libraryId: LIB.movies,
    });

    // The person id round-trips to the person read.
    const person = await ctx.as('GET', `/api/v2/catalog/people/${item.cast[0].person_id}`);
    expect(person.status).toBe(200);
    expect(person.json).toEqual({
      id: item.cast[0].person_id,
      name: 'Ada Star',
      bio: 'Ada bio',
      photo_url: item.cast[0].photo_url,
    });
    // A second read maps to the same decimal ids.
    const again = await ctx.as('GET', `/api/v2/catalog/items/${id}`);
    expect(again.json.cast.map((credit) => credit.person_id)).toEqual(
      item.cast.map((credit) => credit.person_id)
    );
    expect(again.json.versions.map((version) => version.file_id)).toEqual(
      item.versions.map((version) => version.file_id)
    );
  });

  it('test_person_filmography', async () => {
    const ctx = await startCatalog();
    const detail = await ctx.as('GET', `/api/v2/catalog/items/${contentIds.movie(SCENE.movieA)}`);
    const personId = detail.json.cast[0].person_id;
    const res = await ctx.as(
      'GET',
      `/api/v2/catalog?source=person&person_id=${personId}&sort=-year&limit=50`
    );
    expect(res.status).toBe(200);
    expectPage(res.json);
    expect(res.json.items.map((card) => card.content_id)).toEqual([contentIds.movie(SCENE.movieA)]);
    const call = scenesCalls(ctx.core, LIB.movies).at(-1);
    expect(call.query).toMatchObject({
      performerId: PERFORMER.ada,
      sort: 'release_date',
      direction: 'desc',
    });
    expectProblem(
      await ctx.as('GET', '/api/v2/catalog?source=person&person_id=4242'),
      404,
      'not_found'
    );
  });

  it('test_series_seasons_episodes_roll_up_subsidiaries', async () => {
    const ctx = await startCatalog();
    const series = contentIds.series(STUDIO.big);
    const detail = await ctx.as('GET', `/api/v2/catalog/items/${series}`);
    expect(detail.status).toBe(200);
    expectShape(expect, detail.json, {
      content_id: 'string',
      type: 'string',
      title: 'string',
      status: 'string',
      genres: 'array',
      keywords: 'array',
      cast: 'array',
      crew: 'array',
      versions: 'array',
      subtitles: 'array',
      season_count: 'integer',
      episode_count: 'integer',
      user_data: 'object',
    });
    expect(detail.json).toMatchObject({
      content_id: series,
      type: 'series',
      title: 'Big Studio',
      season_count: 3,
      episode_count: 6,
      year: 2023,
    });
    // Core's studioId filter is exact: one query per studio of the tree (top, child, grandchild).
    const studioQueries = scenesCalls(ctx.core, LIB.scenes).map((call) => call.query.studioId);
    expect(new Set(studioQueries)).toEqual(new Set([STUDIO.big, STUDIO.sub, STUDIO.subsub]));

    const seasons = await ctx.as('GET', `/api/v2/catalog/series/${series}/seasons`);
    expect(seasons.status).toBe(200);
    expect(seasons.json.page).toEqual({ has_more: false });
    expect(seasons.json.items.map((season) => season.season_number)).toEqual([2024, 2023, 0]);
    seasons.json.items.forEach((season) =>
      expectShape(expect, season, {
        content_id: 'string',
        season_number: 'integer',
        episode_count: 'integer',
        title: 'string',
      })
    );
    expect(seasons.json.items[0]).toMatchObject({
      content_id: contentIds.season(STUDIO.big, 2024),
      title: '2024',
      episode_count: 4,
    });
    expect(seasons.json.items[2]).toMatchObject({
      content_id: contentIds.season(STUDIO.big, 0),
      title: 'Unknown',
      episode_count: 1,
    });

    const episodes = await ctx.as('GET', `/api/v2/catalog/series/${series}/seasons/2024/episodes`);
    expect(episodes.status).toBe(200);
    expect(episodes.json.page).toEqual({ has_more: false });
    // Order of release in the season, oldest = 1.
    expect(episodes.json.items.map((episode) => [episode.title, episode.episode_number])).toEqual([
      ['Blocked Scene', 1],
      ['Big One', 2],
      ['Sub One', 3],
      ['Big Two', 4],
    ]);
    episodes.json.items.forEach((episode) => {
      expectShape(expect, episode, {
        content_id: 'string',
        season_number: 'integer',
        episode_number: 'integer',
        runtime: 'integer',
        title: 'string',
        user_data: 'object',
      });
      expect(episode.season_number).toBe(2024);
      expect(episode.still_url).toMatch(/^\/api\/bloem\/silo\/image\//);
    });

    // An episode's detail round-trips its id and knows its place.
    const episodeId = contentIds.episode(SCENE.sub2024);
    const episode = await ctx.as('GET', `/api/v2/catalog/items/${episodeId}`);
    expect(episode.json).toMatchObject({
      content_id: episodeId,
      type: 'episode',
      series_id: series,
      series_title: 'Big Studio',
      season_number: 2024,
      episode_number: 3,
    });

    const season = await ctx.as(
      'GET',
      `/api/v2/catalog/items/${contentIds.season(STUDIO.big, 2023)}`
    );
    expect(season.json).toMatchObject({
      type: 'season',
      season_number: 2023,
      episode_count: 1,
      series_id: series,
      title: '2023',
    });
    const one = await ctx.as('GET', `/api/v2/catalog/series/${series}/seasons/0`);
    expect(one.json).toMatchObject({ season_number: 0, episode_count: 1 });
  });

  it('test_watch_detail', async () => {
    const ctx = await startCatalog();
    ctx.core.state.resume.set(SCENE.big2024a, {
      positionMs: 90_250,
      durationMs: 1_800_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    const id = contentIds.episode(SCENE.big2024a);
    const res = await ctx.as('GET', `/api/v2/watch/${id}?library_id=2`);
    expect(res.status).toBe(200);
    expectShape(expect, res.json, {
      content_id: 'string',
      type: 'string',
      title: 'string',
      versions: 'array',
      subtitles: 'array',
      user_data: 'object',
    });
    expect(res.json).toMatchObject({
      content_id: id,
      type: 'episode',
      series_id: contentIds.series(STUDIO.big),
      season_number: 2024,
    });
    expect(res.json.versions).toHaveLength(1);
    expectShape(expect, res.json.versions[0], WATCH_VERSION, 'watch version ');
    expect(res.json.versions[0]).toMatchObject({ duration_seconds: 1800, marker_segments: [] });
    expectShape(expect, res.json.user_data, ROLLUP);
    expect(res.json.user_data.position_seconds).toBe(90.25);
    const files = createFileIndex({ store: ctx.store, ids: ctx.ids });
    expect(await files.resolve(res.json.versions[0].file_id)).toMatchObject({
      renditionId: RENDITION.big2024a,
      sceneId: SCENE.big2024a,
      libraryId: LIB.scenes,
    });
  });
});

describe('Silo client catalog: images', () => {
  it('test_card_images_resolve_with_service_token', async () => {
    const ctx = await startCatalog();
    const detail = await ctx.as('GET', `/api/v2/catalog/items/${contentIds.movie(SCENE.movieA)}`);
    const { poster_url: poster, backdrop_url: backdrop } = detail.json;
    const portrait = detail.json.cast[0].photo_url;
    const before = ctx.core.state.calls.length;
    const cover = await ctx.request('GET', poster);
    expect(cover.status).toBe(200);
    expect(cover.headers['content-type']).toBe('image/jpeg');
    expect(cover.raw.toString()).toBe(`image:scene-cover-${SCENE.movieA.slice(-4)}`);
    const imageCalls = ctx.core.state.calls.slice(before);
    expect(imageCalls[0].path).toBe(
      `/api/v1/libraries/${LIB.movies}/artwork/scene/${SCENE.movieA}/cover`
    );
    for (const call of imageCalls)
      expect(call.headers.get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);
    // No backdrop of its own: the cover.
    const wide = await ctx.request('GET', backdrop);
    expect(wide.status).toBe(200);
    expect(wide.raw.toString()).toBe(`image:scene-cover-${SCENE.movieA.slice(-4)}`);
    ctx.core.state.backdrops.add(SCENE.movieA);
    expect((await ctx.request('GET', backdrop)).raw.toString()).toBe(
      `image:scene-backdrop-${SCENE.movieA.slice(-4)}`
    );
    expect((await ctx.request('GET', portrait)).raw.toString()).toBe(
      `image:performer-portrait-${PERFORMER.ada.slice(-4)}`
    );
    // Bea has no portrait: a bare 404 (the app shows its placeholder).
    expect((await ctx.request('GET', detail.json.cast[1].photo_url)).status).toBe(404);

    const series = await ctx.as('GET', `/api/v2/catalog/items/${contentIds.series(STUDIO.big)}`);
    expect((await ctx.request('GET', series.json.logo_url)).raw.toString()).toBe(
      `image:studio-logo-${STUDIO.big.slice(-4)}`
    );

    // Stable within the ten-minute window, a new URL after it; tampering and expiry are 404.
    const sameWindow = await ctx.as(
      'GET',
      `/api/v2/catalog/items/${contentIds.movie(SCENE.movieA)}`
    );
    expect(sameWindow.json.poster_url).toBe(poster);
    const token = poster.slice('/api/bloem/silo/image/'.length);
    const [payload, sig] = token.split('.');
    expect(
      (await ctx.request('GET', `/api/bloem/silo/image/${payload}.${sig.slice(1)}A`)).status
    ).toBe(404);
    expect((await ctx.request('GET', `/api/bloem/silo/poster/${token}`)).status).toBe(404);
    ctx.clock.advance(2 * 3600);
    expect((await ctx.request('GET', poster)).status).toBe(404);
  });
});

describe('Silo client catalog: favorites, watchlist, watched', () => {
  it('test_scene_favorite_round_trip', async () => {
    const ctx = await startCatalog();
    const id = contentIds.movie(SCENE.movieB);
    expect((await ctx.as('PUT', `/api/v2/favorites/${id}`)).status).toBe(204);
    const put = ctx.core.state.calls.find(
      (call) => call.method === 'PUT' && call.path.endsWith('/favorite')
    );
    expect(put.path).toBe(`/api/v1/libraries/${LIB.movies}/scenes/${SCENE.movieB}/favorite`);
    expect(put.query.clearGeneration).toBe('1');
    const one = await ctx.as('GET', `/api/v2/favorites/${id}`);
    expect(one.status).toBe(200);
    expect(one.json).toEqual({ item_id: id, added_at: '2026-11-30T13:00:00.000Z' });
    const card = await ctx.as('GET', `/api/v2/catalog/items/${id}`);
    expect(card.json.user_state.is_favorite).toBe(true);

    const list = await ctx.as('GET', '/api/v2/favorites?limit=10&image_size=small');
    expect(list.status).toBe(200);
    expect(list.json.page).toEqual({ has_more: false });
    expect(list.json.items.map((item) => item.content_id)).toEqual([id]);
    const viaCatalog = await ctx.as('GET', '/api/v2/catalog?source=favorites&limit=10');
    expectPage(viaCatalog.json);
    expect(viaCatalog.json.items.map((item) => item.content_id)).toEqual([id]);

    expect((await ctx.as('DELETE', `/api/v2/favorites/${id}`)).status).toBe(204);
    expectProblem(await ctx.as('GET', `/api/v2/favorites/${id}`), 404, 'not_found');
    // Deleting again is still 204.
    expect((await ctx.as('DELETE', `/api/v2/favorites/${id}`)).status).toBe(204);
  });

  it('test_series_favorite_is_studio_favorite', async () => {
    const ctx = await startCatalog();
    const id = contentIds.series(STUDIO.big);
    expect((await ctx.as('PUT', `/api/v2/favorites/${id}`)).status).toBe(204);
    const put = ctx.core.state.calls.find(
      (call) => call.method === 'PUT' && call.path.startsWith('/api/v1/favorites/studios/')
    );
    expect(put.path).toBe(`/api/v1/favorites/studios/${STUDIO.big}`);
    expect(put.query.clearGeneration).toBe('2');
    expect(put.body).toEqual({ name: 'Big Studio' });
    expect((await ctx.as('GET', `/api/v2/favorites/${id}`)).json.item_id).toBe(id);
    const list = await ctx.as('GET', '/api/v2/favorites');
    expect(list.json.items[0]).toMatchObject({
      content_id: id,
      type: 'series',
      user_state: { is_favorite: true },
    });
    expectProblem(
      await ctx.as('PUT', `/api/v2/favorites/${contentIds.season(STUDIO.big, 2024)}`),
      404,
      'not_found'
    );
  });

  it('test_favorite_retries_after_clear', async () => {
    const ctx = await startCatalog();
    let first = true;
    const original = ctx.core.fetchImpl.getMockImplementation();
    ctx.core.fetchImpl.mockImplementation(async (url, init) => {
      if (first && String(url).endsWith('/api/v1/user-data')) {
        first = false;
        return Response.json({ clearGenerations: { scene_favorites: 0 } });
      }
      return original(url, init);
    });
    expect(
      (await ctx.as('PUT', `/api/v2/favorites/${contentIds.movie(SCENE.movieB)}`)).status
    ).toBe(204);
    const writes = ctx.core.state.calls.filter((call) => call.path.endsWith('/favorite'));
    expect(writes.map((call) => call.query.clearGeneration)).toEqual(['0', '1']);
  });

  it('test_watchlist_is_a_no_op', async () => {
    const ctx = await startCatalog();
    const id = contentIds.movie(SCENE.movieA);
    expect((await ctx.as('PUT', `/api/v2/watchlist/${id}`)).status).toBe(204);
    expect((await ctx.as('DELETE', `/api/v2/watchlist/${id}`)).status).toBe(204);
    expect((await ctx.as('GET', '/api/v2/watchlist?limit=20')).json).toEqual({
      items: [],
      page: { has_more: false },
    });
    const page = await ctx.as('GET', '/api/v2/catalog?source=watchlist');
    expectPage(page.json);
    expect(page.json.items).toEqual([]);
  });

  it('test_watched_and_unwatched', async () => {
    const ctx = await startCatalog();
    ctx.core.state.resume.set(SCENE.movieA, {
      positionMs: 1000,
      durationMs: 5_400_000,
      updatedAt: '2026-11-30T20:00:00Z',
    });
    const id = contentIds.movie(SCENE.movieA);
    expect((await ctx.as('POST', `/api/v2/watched/${id}`)).status).toBe(204);
    const put = ctx.core.state.calls.find(
      (call) => call.method === 'PUT' && call.path === `/api/v1/history/${SCENE.movieA}`
    );
    expect(put.query.clearGeneration).toBe('5');
    expect(put.body).toMatchObject({
      plays: 1,
      watchedSeconds: 5400,
      durationSeconds: 5400,
      title: 'Alpha Movie',
    });
    expect(put.body.performers).toEqual([
      { id: PERFORMER.ada, name: 'Ada Star' },
      { id: PERFORMER.bea, name: 'Bea Star' },
    ]);
    expect(ctx.core.state.resume.has(SCENE.movieA)).toBe(false);
    let detail = await ctx.as('GET', `/api/v2/catalog/items/${id}`);
    expect(detail.json.user_state.played).toBe(true);
    expect(detail.json.user_data).toMatchObject({
      played: true,
      watched_count: 1,
      unplayed_count: 0,
    });
    const history = await ctx.as('GET', '/api/v2/catalog?source=history&limit=10');
    expectPage(history.json);
    expect(history.json.items.map((card) => card.content_id)).toEqual([id]);

    expect((await ctx.as('DELETE', `/api/v2/watched/${id}`)).status).toBe(204);
    detail = await ctx.as('GET', `/api/v2/catalog/items/${id}`);
    expect(detail.json.user_state.played).toBe(false);

    // A season at once.
    expect(
      (await ctx.as('POST', `/api/v2/watched/${contentIds.season(STUDIO.big, 2023)}`)).status
    ).toBe(204);
    const seasons = await ctx.as(
      'GET',
      `/api/v2/catalog/series/${contentIds.series(STUDIO.big)}/seasons`
    );
    expect(
      seasons.json.items.find((season) => season.season_number === 2023).user_data
    ).toMatchObject({ played: true, watched_count: 1 });
    expectProblem(await ctx.as('POST', '/api/v2/watched/nope'), 404, 'not_found');
  });
});

describe('Silo client catalog: mounted in the façade', () => {
  it('test_facade_mounts_catalog_and_image_routes', async () => {
    const { startFacade, closeServers } = await import('./helpers/facade.js');
    try {
      const ctx = await startFacade();
      const res = await ctx.request('GET', '/api/v2/home/sections');
      expect(res.status).toBe(401);
      expect(res.headers['content-type']).toMatch(/^application\/problem\+json/);
      const image = await ctx.request('GET', '/api/bloem/silo/image/not.valid');
      expect(image.status).toBe(404);
    } finally {
      await closeServers();
    }
  });
});
