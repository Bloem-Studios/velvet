import { createHash } from 'node:crypto';

import express from 'express';

import { CoreUnavailableError } from './core.js';
import { contentIds } from './ids.js';
import { createImageUrl } from './posters.js';
import { sendProblem } from './problem.js';
import { CoreRequestError } from './userCore.js';
import { siloInstant } from './wire.js';
import {
  CatalogInputError,
  listSegment,
  mediaType,
  mixedSceneCards,
  pageLimit,
  pageSegments,
  parseSort,
  querySegments,
  scenesSegment,
  sceneOrder,
} from './catalogBrowse.js';
import {
  compact,
  createArtwork,
  fileVersion,
  renditionsOf,
  runtimeMinutes,
  sceneCard,
  sceneRollup,
  scenesRollup,
  sceneUserState,
  studioCard,
  studioUserState,
  watchFileVersion,
} from './catalogCards.js';
import { createCatalogData, isUuid, mapLimit, releaseYear } from './catalogData.js';
import { createFileIndex } from './fileIndex.js';

// Bloem: the Silo client apps' browsing (step 2 of docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md):
// home sections, catalog browse/search/query, item, series, season, episode and person detail, watch detail,
// favorites, watchlist and watched. `registerCatalogRoutes(router, deps)`; deps include `requireSiloUser` (sets
// req.siloUser = { identity, credential, core }, core = Core as the user, userCore.js), `ids` (ids.js),
// `libraries` ({ movieLibraryIds, vrLibraryIds }), `posterKey`, `store`, `rateLimiter`, `logger`, `now`.
// The card artwork route itself (/api/bloem/silo/image/…) is posters.registerImageRoute.
//
// Mapping (design): a movie library's scenes are movies; in a scene library (Scenes, VR) a top studio is a series
// (subsidiaries roll up), its scenes of one release year a season (season_number = year, 0 = unknown, newest
// first), a scene an episode (episode_number = order of release in the season, oldest = 1); a scene without a
// studio is a movie. Performers are people (decimal ids), tags genres, renditions files (decimal ids).
//
// Choices: the watchlist is not Velvet's (Velvet has none): PUT/DELETE answer 204 and change nothing, lists are
// empty, in_watchlist is false. A series favorite is a studio favorite; a season cannot be a favorite (404).
// Watched = a full viewing in Velvet's history (history PUT) and no resume point; unwatched removes the resume
// point and records the time (Velvet cannot forget one history entry), so earlier viewings stop counting.
// The user's web content category and blocked entities apply to every scene list Core filters (browse, search,
// recently added, person, series); continue, favorites and history lists drop blocked entities but cannot apply
// the content category (Core lists them unfiltered). Velvet's markers are content markers, not intro/credits, so
// watch versions carry `marker_segments: []`; catalog filters are accepted and ignored (never 422).

const SECTION_LIMIT = 20;
const SECTION_ITEMS_LIMIT = 50;
const BULK_WATCHED_MAX = 500;
const EMPTY_FILTERS = Object.freeze({
  authors: [],
  content_ratings: [],
  countries: [],
  genres: [],
  narrators: [],
  networks: [],
  original_languages: [],
  series: [],
  studios: [],
  technical: { audio_languages: [], resolutions: [], subtitle_languages: [] },
});
const FALLBACK_INSTANT = '1970-01-01T00:00:00.000Z';

class NotFound extends Error {
  constructor(detail = 'The item was not found.') {
    super(detail);
    this.name = 'NotFound';
  }
}

const text = (value) => (typeof value === 'string' ? value : '');
const list = (value) => (Array.isArray(value) ? value : []);
const lower = (value) => String(value).toLowerCase();

/** A stable cache and store key for the signed-in account (never the raw identity). */
function userKeyOf(siloUser) {
  const identity = siloUser?.identity ?? {};
  const raw =
    identity.accountDigest ||
    (identity.subject ? `${identity.issuer ?? ''}\0${identity.subject}` : '') ||
    identity.username ||
    siloUser?.credential?.username ||
    '';
  return raw ? createHash('sha256').update(String(raw)).digest('hex').slice(0, 32) : null;
}

const safeLog = (logger, level, message, fields) => {
  try {
    logger?.[level]?.(message, fields);
  } catch {
    // Logging never changes an answer.
  }
};

/** Maps a failure to Silo's problem answers (problem.js). */
function failWith(error, res, next, logger) {
  if (res.headersSent) return next(error);
  if (error instanceof NotFound) return sendProblem(res, 404, 'not_found', error.message);
  if (error instanceof CatalogInputError) return sendProblem(res, 400, error.code, error.message);
  if (error instanceof CoreRequestError) {
    if (error.status === 404) return sendProblem(res, 404, 'not_found', 'The item was not found.');
    if (error.status === 401) return sendProblem(res, 401, 'unauthenticated');
    if (error.status === 403) return sendProblem(res, 403, 'forbidden');
    if (error.status === 409 || error.status === 428) return sendProblem(res, 409, 'conflict');
    return sendProblem(res, 400, 'invalid_request');
  }
  if (error instanceof CoreUnavailableError) {
    safeLog(logger, 'error', 'Silo façade: Velvet Core did not answer', {
      operation: error.operation,
      ...(error.status ? { status: error.status } : {}),
      ...(error.reason ? { reason: error.reason } : {}),
    });
    return sendProblem(res, 503, 'service_unavailable');
  }
  if (error?.type === 'entity.parse.failed' || error?.status === 400) {
    return sendProblem(res, 400, 'invalid_request');
  }
  if (error?.status === 413) return sendProblem(res, 413, 'payload_too_large');
  safeLog(logger, 'error', 'Silo façade catalog request failed', {
    reason: error?.name || 'error',
  });
  return sendProblem(res, 500, 'internal_error');
}

export function registerCatalogRoutes(router, deps) {
  const {
    requireSiloUser,
    ids,
    libraries: roles,
    posterKey,
    store,
    rateLimiter = (req, res, next) => next(),
    logger,
    now = Date.now,
  } = deps;
  const data = deps.catalogData ?? createCatalogData({ ids, libraries: roles, store, now });
  // File ids come from the file index, which remembers each rendition's scene and library for playback start.
  const files = deps.fileIndex ?? createFileIndex({ store, ids });
  const fileIdsOf = (renditions, sceneId, libraryId) =>
    Promise.all(
      renditions.map((rendition) =>
        files.fileIdFor({ renditionId: lower(rendition.id), sceneId, libraryId })
      )
    );
  const artwork = createArtwork(createImageUrl({ posterKey, now }));
  const parseJson = express.json({ limit: '64kb' });
  const jsonBody = (req, res, next) =>
    parseJson(req, res, (error) => (error ? failWith(error, res, next, logger) : next()));

  /** A request's catalog context: Core as the user, caches, card builders. */
  function contextOf(req) {
    const user = { core: req.siloUser.core, key: userKeyOf(req.siloUser) };
    let personal;
    const ctx = {
      data,
      user,
      artwork,
      personal: () => (personal ??= data.personalState(user)),
      async sceneCards(library, items, extras = () => undefined) {
        const [tree, state] = await Promise.all([
          library.role === 'series' ? data.studioTree(user, library.id) : null,
          ctx.personal(),
        ]);
        return items
          .filter((scene) => isUuid(scene?.id))
          .map((scene) =>
            sceneCard(scene, {
              role: library.role,
              series: library.role === 'series' ? data.seriesOfScene(tree, scene) : null,
              personal: state,
              artwork,
              ...(extras(scene) ?? {}),
            })
          );
      },
    };
    return ctx;
  }

  const route = (handler) => async (req, res, next) => {
    try {
      res.set('Cache-Control', 'no-store');
      await handler(req, res, contextOf(req));
    } catch (error) {
      failWith(error, res, next, logger);
    }
  };
  const get = (path, handler) => router.get(path, rateLimiter, requireSiloUser, route(handler));
  const on = (method, path, ...handlers) =>
    router[method](
      path,
      rateLimiter,
      requireSiloUser,
      ...handlers.slice(0, -1),
      route(handlers.at(-1))
    );

  // ---- scenes and studios by Silo id ----------------------------------------------------------------------------

  /** A scene's detail and list item (with performers, studios, tags): `{ detail, item, library }`. */
  async function sceneById(ctx, sceneId) {
    const [detailAnswer, summaries] = await Promise.all([
      ctx.user.core.json('GET', `/api/v1/scenes/${encodeURIComponent(sceneId)}`),
      ctx.data.sceneSummaries(ctx.user, [sceneId]),
    ]);
    if (detailAnswer.status === 404 || detailAnswer.status === 400) throw new NotFound();
    if (detailAnswer.status >= 500) {
      throw new CoreUnavailableError('get scene', { status: detailAnswer.status });
    }
    if (detailAnswer.status !== 200 || !detailAnswer.body) {
      throw new CoreRequestError('get scene', detailAnswer.status, '');
    }
    const detail = detailAnswer.body;
    const libraryId = lower(detail.library?.id ?? summaries.get(sceneId)?.libraryId ?? '');
    const library = (await ctx.data.libraryById(ctx.user, libraryId)) ?? {
      id: libraryId,
      name: text(detail.library?.name),
      role: ctx.data.roleOf(libraryId),
    };
    const item = summaries.get(sceneId) ?? {
      id: sceneId,
      libraryId,
      title: detail.title,
      description: detail.description,
      releaseDate: detail.releaseDate,
      performers: [],
      studios: [],
      tags: [],
      durationMs: renditionsOf(detail)[0]?.durationMs ?? 0,
      createdAt: detail.createdAt,
      artworkState: detail.artworkState,
      artworkUrl: detail.artworkUrl,
    };
    return { detail, item: { ...item, libraryId }, library };
  }

  /** A scene list item (summaries) by id, or NotFound. */
  async function sceneItem(ctx, sceneId) {
    const found = (await ctx.data.sceneSummaries(ctx.user, [sceneId])).get(sceneId);
    if (!found) throw new NotFound();
    return found;
  }

  /** The user's resume point for a scene, or null. */
  async function resumeOf(ctx, libraryId, sceneId) {
    try {
      const answer = await ctx.user.core.json(
        'GET',
        `/api/v1/libraries/${encodeURIComponent(libraryId)}/scenes/${encodeURIComponent(sceneId)}/resume`
      );
      return answer.status === 200 && answer.body ? answer.body : null;
    } catch (error) {
      if (error instanceof CoreUnavailableError && !error.status) throw error;
      return null;
    }
  }

  /** A studio of one of the user's scene libraries: `{ studio, tree, library }`, or NotFound. */
  async function studioById(ctx, studioId) {
    const libraries = (await ctx.data.listLibraries(ctx.user)).filter(
      (library) => library.role === 'series'
    );
    const trees = await Promise.all(
      libraries.map((library) => ctx.data.studioTree(ctx.user, library.id))
    );
    for (let i = 0; i < libraries.length; i += 1) {
      const studio = trees[i].byId.get(studioId);
      if (studio) return { studio, tree: trees[i], library: libraries[i] };
    }
    throw new NotFound();
  }

  /** The series for a scene of a scene library: `{ id, name }` or null. */
  async function seriesForScene(ctx, library, item) {
    if (library.role !== 'series') return null;
    const tree = await ctx.data.studioTree(ctx.user, library.id);
    return ctx.data.seriesOfScene(tree, item);
  }

  const seasonTitle = (year) => (year ? String(year) : 'Unknown');

  // ---- home and library sections --------------------------------------------------------------------------------

  const section = (id, sectionType, title, items, { limit, total } = {}) => ({
    id,
    section_type: sectionType,
    title,
    featured: false,
    item_limit: limit ?? items.length,
    total_count: total ?? items.length,
    is_custom: false,
    customized: false,
    items,
  });

  async function continueSection(ctx, id, path, limit) {
    const [body, settings] = await Promise.all([
      ctx.user.core.send('GET', path, { query: { limit } }).catch((error) => {
        if (error instanceof CoreRequestError) return { items: [] };
        throw error;
      }),
      ctx.data.visualSettings(ctx.user),
    ]);
    const rows = list(body?.items).filter(
      (row) => isUuid(row?.scene?.id) && !ctx.data.sceneHidden(settings, row.scene)
    );
    const progress = new Map(rows.map((row) => [lower(row.scene.id), row]));
    const cards = await mixedSceneCards(
      ctx,
      rows.map((row) => row.scene),
      (scene) => ({ progress: progress.get(lower(scene.id)) })
    );
    return section(id, 'continue_watching', 'Continue Watching', cards, { limit });
  }

  async function recentSection(ctx, id, library, limit) {
    const settings = await ctx.data.visualSettings(ctx.user);
    const page = await ctx.data.listScenes(ctx.user, library.id, {
      ...ctx.data.sceneFilterQuery(settings),
      sort: 'created_at',
      direction: 'desc',
      limit,
    });
    const cards = await ctx.sceneCards(library, page.items);
    return section(id, 'recently_added', `Recently Added in ${library.name}`, cards, {
      limit,
      total: page.total,
    });
  }

  async function studiosSection(ctx, id, library, limit) {
    const [tree, settings, personal] = await Promise.all([
      ctx.data.studioTree(ctx.user, library.id),
      ctx.data.visualSettings(ctx.user),
      ctx.personal(),
    ]);
    const tops = tree
      .tops()
      .filter((studio) => !settings.exclude.studios.includes(studio.id))
      .map((studio) => ({ studio, count: tree.rolledCount(studio.id) }))
      .filter((entry) => entry.count > 0)
      .sort((a, b) => b.count - a.count || a.studio.name.localeCompare(b.studio.name));
    const cards = tops
      .slice(0, limit)
      .map((entry) => studioCard(entry.studio, { personal, artwork }));
    return section(id, 'popular', 'Top Studios', cards, { limit, total: tops.length });
  }

  async function favoritesSection(ctx, id, library, limit) {
    const [body, settings] = await Promise.all([
      ctx.user.core
        .send('GET', `/api/v1/libraries/${encodeURIComponent(library.id)}/favorites`, {
          query: { limit },
        })
        .catch((error) => {
          if (error instanceof CoreRequestError) return { items: [] };
          throw error;
        }),
      ctx.data.visualSettings(ctx.user),
    ]);
    const scenes = list(body?.items)
      .map((row) => row?.scene)
      .filter((scene) => isUuid(scene?.id) && !ctx.data.sceneHidden(settings, scene));
    const cards = await ctx.sceneCards(library, scenes);
    return section(id, 'favorites', 'Favorites', cards, { limit });
  }

  // Section ids: continue_watching, recently-added-<lib>, library-<lib>-{continue|recent|studios|favorites}.
  async function sectionById(ctx, id, limit) {
    if (id === 'continue_watching') return continueSection(ctx, id, '/api/v1/continue', limit);
    let match = /^recently-added-([1-9][0-9]{0,9})$/.exec(id);
    if (match) {
      const library = await ctx.data.libraryByDecimal(ctx.user, match[1]);
      if (library) return recentSection(ctx, id, library, limit);
    }
    match = /^library-([1-9][0-9]{0,9})-(continue|recent|studios|favorites)$/.exec(id);
    if (match) {
      const library = await ctx.data.libraryByDecimal(ctx.user, match[1]);
      if (library) return librarySection(ctx, library, match[2], limit);
    }
    throw new NotFound('The section was not found.');
  }

  function librarySection(ctx, library, kind, limit) {
    const id = `library-${library.decimal}-${kind}`;
    if (kind === 'continue') {
      return continueSection(
        ctx,
        id,
        `/api/v1/libraries/${encodeURIComponent(library.id)}/continue`,
        limit
      );
    }
    if (kind === 'recent') return recentSection(ctx, id, library, limit);
    if (kind === 'studios') return studiosSection(ctx, id, library, limit);
    return favoritesSection(ctx, id, library, limit);
  }

  get('/api/v2/home/sections', async (req, res, ctx) => {
    const libraries = await ctx.data.listLibraries(ctx.user);
    const sections = await Promise.all([
      continueSection(ctx, 'continue_watching', '/api/v1/continue', SECTION_LIMIT),
      ...libraries.map((library) =>
        recentSection(ctx, `recently-added-${library.decimal}`, library, SECTION_LIMIT)
      ),
    ]);
    res.json({ sections: sections.filter((entry) => entry.items.length > 0) });
  });

  get('/api/v2/home/sections/:id/items', async (req, res, ctx) => {
    res.json(await sectionById(ctx, String(req.params.id), SECTION_ITEMS_LIMIT));
  });

  get('/api/v2/library/:id/sections', async (req, res, ctx) => {
    const library = await ctx.data.libraryByDecimal(ctx.user, String(req.params.id));
    if (!library) throw new NotFound('The library was not found.');
    const kinds =
      library.role === 'series'
        ? ['continue', 'recent', 'studios', 'favorites']
        : ['continue', 'recent', 'favorites'];
    const sections = await Promise.all(
      kinds.map((kind) => librarySection(ctx, library, kind, SECTION_LIMIT))
    );
    res.json({ sections: sections.filter((entry) => entry.items.length > 0) });
  });

  get('/api/v2/library/:id/sections/:sectionId/items', async (req, res, ctx) => {
    const library = await ctx.data.libraryByDecimal(ctx.user, String(req.params.id));
    const id = String(req.params.sectionId);
    if (!library || !id.startsWith(`library-${library.decimal}-`))
      throw new NotFound('The section was not found.');
    res.json(await sectionById(ctx, id, SECTION_ITEMS_LIMIT));
  });

  // Dismissing a continue-watching card removes its resume point; any other dismissal is accepted and ignored.
  on('put', '/api/v2/home/dismissals/:kind/:id', async (req, res, ctx) => {
    const kind = String(req.params.kind);
    const parsed = contentIds.parse(String(req.params.id));
    if (['continue_watching', 'in_progress'].includes(kind) && parsed?.sceneId) {
      const found = (await ctx.data.sceneSummaries(ctx.user, [parsed.sceneId])).get(parsed.sceneId);
      if (found) await deleteResume(ctx, lower(found.libraryId), parsed.sceneId);
      ctx.data.forgetPersonal(ctx.user);
    }
    res.status(204).end();
  });
  on('delete', '/api/v2/home/dismissals/:kind/:id', async (req, res) => {
    res.status(204).end();
  });

  // ---- browse and search ----------------------------------------------------------------------------------------

  /** Reads Silo's catalog parameters from a GET query or a POST body. */
  function catalogParams(source) {
    const value = (name) => {
      const raw = source?.[name];
      if (typeof raw === 'string') return raw;
      if (typeof raw === 'number' && Number.isFinite(raw)) return String(raw);
      return '';
    };
    const seekRaw = value('seek');
    return {
      source: value('source') || 'query',
      libraryId: value('library_id'),
      personId: value('person_id'),
      sectionId: value('section_id'),
      type: mediaType(value('type')),
      q: value('q'),
      sort: parseSort(value('sort'), value('order')),
      limit: pageLimit(value('limit')),
      cursor: value('cursor'),
      seek: /^\d{1,9}$/.test(seekRaw) ? Number(seekRaw) : undefined,
    };
  }

  async function browse(ctx, params) {
    const empty = async () => ({ segments: [], effective: undefined });
    let plan;
    if (params.type === 'other') {
      plan = await empty();
    } else if (params.source === 'query') {
      let libraries;
      if (params.libraryId) {
        const library = await ctx.data.libraryByDecimal(ctx.user, params.libraryId);
        if (!library) throw new NotFound('The library was not found.');
        libraries = [library];
      } else {
        libraries = await ctx.data.listLibraries(ctx.user);
      }
      plan = await querySegments(ctx, libraries, params);
    } else if (params.source === 'person') {
      plan = await personSegments(ctx, params);
    } else if (params.source === 'favorites') {
      plan = {
        segments: [
          listSegment(
            () => favoriteCards(ctx, params),
            async (cards) => cards
          ),
        ],
      };
    } else if (params.source === 'history') {
      plan = { segments: [historySegment(ctx)] };
    } else if (params.source === 'section' && params.sectionId) {
      // A home or library section's items as a catalog page (the section's own items).
      const found = await sectionById(ctx, params.sectionId, SECTION_ITEMS_LIMIT);
      plan = {
        segments: [
          listSegment(
            () => found.items,
            async (cards) => cards
          ),
        ],
      };
    } else {
      // The watchlist and collections Velvet does not have: an empty page.
      plan = await empty();
    }
    const page = await pageSegments(plan.segments, {
      limit: params.limit,
      cursor: params.cursor,
      seek: params.seek,
      now,
    });
    return plan.effective ? { ...page, effective_sort: plan.effective } : page;
  }

  async function personSegments(ctx, params) {
    const performer = await performerById(ctx, params.personId);
    const library = (await ctx.data.libraryById(ctx.user, performer.libraryId)) ?? {
      id: performer.libraryId,
      role: ctx.data.roleOf(performer.libraryId),
    };
    // A performer's credits are scenes; Velvet has no series a person is credited in.
    if (params.type === 'series') return { segments: [] };
    const settings = await ctx.data.visualSettings(ctx.user);
    const sort = params.sort.given ? params.sort : parseSort('-year');
    const order = sceneOrder(sort, false);
    return {
      segments: [
        scenesSegment(
          ctx.data,
          ctx.user,
          library,
          { ...ctx.data.sceneFilterQuery(settings), ...order.query, performerId: performer.id },
          (items) => ctx.sceneCards(library, items)
        ),
      ],
      effective: order.effective,
    };
  }

  function historySegment(ctx) {
    return listSegment(
      async () => (await ctx.personal()).history.map((entry) => lower(entry.sceneId)),
      async (sceneIds) => {
        const [found, settings] = await Promise.all([
          ctx.data.sceneSummaries(ctx.user, sceneIds),
          ctx.data.visualSettings(ctx.user),
        ]);
        const scenes = sceneIds
          .map((id) => found.get(id))
          .filter((scene) => scene && !ctx.data.sceneHidden(settings, scene));
        return mixedSceneCards(ctx, scenes);
      }
    );
  }

  /** Every favorite as a card, newest first: favorite studios (series) and favorite scenes. */
  async function favoriteCards(ctx, params = {}) {
    const [personal, settings, libraries] = await Promise.all([
      ctx.personal(),
      ctx.data.visualSettings(ctx.user),
      ctx.data.listLibraries(ctx.user),
    ]);
    const wantedLibrary = params.libraryId
      ? await ctx.data.libraryByDecimal(ctx.user, params.libraryId)
      : null;
    if (params.libraryId && !wantedLibrary) return [];
    const entries = [];
    if (personal.favoriteStudios.size > 0) {
      const sceneLibraries = libraries.filter((library) => library.role === 'series');
      const trees = await Promise.all(
        sceneLibraries.map((library) => ctx.data.studioTree(ctx.user, library.id))
      );
      for (const [studioId, favorite] of personal.favoriteStudios) {
        const index = trees.findIndex((tree) => tree.byId.has(studioId));
        if (index < 0 || settings.exclude.studios.includes(studioId)) continue;
        if (wantedLibrary && sceneLibraries[index].id !== wantedLibrary.id) continue;
        entries.push({
          at: favorite.createdAt,
          card: studioCard(trees[index].byId.get(studioId), { personal, artwork }),
        });
      }
    }
    const scenes = [...personal.favoriteScenes.values()]
      .filter((favorite) => !ctx.data.sceneHidden(settings, favorite.scene))
      .filter((favorite) => !wantedLibrary || lower(favorite.scene.libraryId) === wantedLibrary.id);
    const cards = await mixedSceneCards(
      ctx,
      scenes.map((favorite) => favorite.scene)
    );
    const at = new Map(scenes.map((favorite) => [lower(favorite.scene.id), favorite.createdAt]));
    for (const card of cards) {
      const parsed = contentIds.parse(card.content_id);
      entries.push({ at: at.get(parsed?.sceneId) ?? '', card });
    }
    return entries
      .filter((entry) => !params.type || entry.card.type === params.type)
      .sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0))
      .map((entry) => entry.card);
  }

  get('/api/v2/catalog', async (req, res, ctx) => {
    res.json(await browse(ctx, catalogParams(req.query)));
  });

  on('post', '/api/v2/catalog/query', jsonBody, async (req, res, ctx) => {
    const body =
      req.body && typeof req.body === 'object' && !Array.isArray(req.body) ? req.body : {};
    res.json(await browse(ctx, catalogParams({ ...req.query, ...body })));
  });

  get('/api/v2/catalog/filters', async (req, res) => {
    res.json(EMPTY_FILTERS);
  });

  // ---- detail ---------------------------------------------------------------------------------------------------

  async function performerById(ctx, decimal) {
    const uuid = await ids.fromDecimal('person', String(decimal ?? ''));
    if (!uuid) throw new NotFound('The person was not found.');
    const answer = await ctx.user.core.json('GET', `/api/v1/entities/${encodeURIComponent(uuid)}`);
    if (answer.status >= 500)
      throw new CoreUnavailableError('get entity', { status: answer.status });
    const entity = answer.body?.entity;
    if (
      answer.status !== 200 ||
      !entity ||
      entity.kind !== 'performer' ||
      !isUuid(entity.libraryId)
    ) {
      throw new NotFound('The person was not found.');
    }
    return { ...entity, id: lower(entity.id), libraryId: lower(entity.libraryId) };
  }

  async function castOf(item) {
    const performers = list(item.performers).filter((performer) => isUuid(performer?.id));
    return Promise.all(
      performers.map(async (performer, order) =>
        // Apple requires `character` (a string, '' here), so it is added after compact().
        ({
          ...compact({
            name: text(performer.name) || 'Unknown',
            order,
            person_id: await ids.toDecimal('person', lower(performer.id)),
            photo_url: artwork.portrait(lower(performer.id), lower(item.libraryId)),
          }),
          character: '',
        })
      )
    );
  }

  const crewOf = (detail) => {
    const crew = list(detail.credits)
      .filter((credit) => credit?.role && credit.role !== 'cast' && text(credit.name))
      .map((credit) => ({
        name: credit.name,
        job: credit.role.charAt(0).toUpperCase() + credit.role.slice(1),
      }));
    if (
      text(detail.director) &&
      !crew.some((entry) => entry.job === 'Director' && entry.name === detail.director)
    ) {
      crew.unshift({ name: detail.director, job: 'Director' });
    }
    return crew;
  };

  async function episodeNumberOf(ctx, library, series, item) {
    try {
      const loaded = await ctx.data.seriesScenes(ctx.user, library.id, series.id);
      const season = loaded?.seasons.find((entry) => entry.year === releaseYear(item.releaseDate));
      const index = season
        ? season.episodes.findIndex((scene) => lower(scene.id) === lower(item.id))
        : -1;
      return index >= 0 ? index + 1 : undefined;
    } catch {
      return undefined;
    }
  }

  async function sceneDetail(ctx, contentId, parsed) {
    const { detail, item, library } = await sceneById(ctx, parsed.sceneId);
    const renditions = renditionsOf(detail);
    const addedAt =
      siloInstant(detail.createdAt) ?? siloInstant(item.createdAt) ?? FALLBACK_INSTANT;
    const series = parsed.type === 'episode' ? await seriesForScene(ctx, library, item) : null;
    const [resume, personal, cast, fileIds, episodeNumber] = await Promise.all([
      resumeOf(ctx, library.id, parsed.sceneId),
      ctx.personal(),
      castOf(item),
      fileIdsOf(renditions, lower(detail.id || parsed.sceneId), library.id),
      series ? episodeNumberOf(ctx, library, series, item) : undefined,
    ]);
    const year = releaseYear(item.releaseDate || detail.releaseDate);
    const durationMs = renditions[0]?.durationMs ?? item.durationMs;
    return compact({
      content_id: contentId,
      type: parsed.type,
      title: text(detail.title) || text(item.title) || 'Untitled',
      status: 'released',
      genres: list(item.tags)
        .map((tag) => text(tag?.name))
        .filter(Boolean),
      keywords: [],
      cast,
      crew: crewOf(detail),
      versions: renditions.map((rendition, index) =>
        fileVersion(rendition, fileIds[index], addedAt)
      ),
      subtitles: [],
      overview: text(detail.description) || text(item.description),
      year: year || undefined,
      release_date: text(item.releaseDate || detail.releaseDate),
      air_date:
        parsed.type === 'episode' ? text(item.releaseDate || detail.releaseDate) : undefined,
      runtime: runtimeMinutes(durationMs),
      duration_seconds: Number(durationMs) > 0 ? Math.round(Number(durationMs)) / 1000 : undefined,
      added_at: addedAt,
      poster_url: artwork.sceneCover(item),
      backdrop_url: artwork.sceneBackdrop(item),
      studios: list(item.studios)
        .map((studio) => text(studio?.name))
        .filter(Boolean),
      series_id: series ? contentIds.series(series.id) : undefined,
      series_title: series?.name,
      season_number: series ? year : undefined,
      episode_number: episodeNumber,
      position_seconds:
        Number(resume?.positionMs) > 0 ? Number(resume.positionMs) / 1000 : undefined,
      progress_updated_at: resume ? siloInstant(resume.updatedAt) : undefined,
      user_state: sceneUserState(personal, parsed.sceneId),
      user_data: sceneRollup(personal, parsed.sceneId, resume),
    });
  }

  async function seriesOrThrow(ctx, studioId) {
    const found = await studioById(ctx, studioId);
    const loaded = await ctx.data.seriesScenes(ctx.user, found.library.id, studioId);
    if (!loaded) throw new NotFound();
    return { ...found, loaded };
  }

  async function seriesDetail(ctx, contentId, studioId) {
    const { studio, loaded } = await seriesOrThrow(ctx, studioId);
    const personal = await ctx.personal();
    const newest = loaded.scenes[0];
    const years = loaded.seasons.map((season) => season.year).filter(Boolean);
    return compact({
      content_id: contentId,
      type: 'series',
      title: studio.name,
      status: 'continuing',
      genres: [],
      keywords: [],
      cast: [],
      crew: [],
      versions: [],
      subtitles: [],
      overview: studio.description,
      year: years.length ? Math.min(...years) : undefined,
      added_at: siloInstant(studio.createdAt),
      poster_url: artwork.studioLogo(studio),
      logo_url: artwork.studioLogo(studio),
      backdrop_url: newest ? artwork.sceneBackdrop(newest) : undefined,
      studios: [studio.name],
      season_count: loaded.seasons.length,
      episode_count: loaded.scenes.length,
      user_state: studioUserState(
        personal,
        studio.id,
        loaded.scenes.map((scene) => lower(scene.id))
      ),
      user_data: scenesRollup(personal, loaded.scenes),
    });
  }

  function seasonOf(loaded, year) {
    const season = loaded.seasons.find((entry) => entry.year === year);
    if (!season) throw new NotFound('The season was not found.');
    return season;
  }

  const seasonItem = (studio, season, personal) =>
    compact({
      content_id: contentIds.season(studio.id, season.year),
      season_number: season.year,
      episode_count: season.episodes.length,
      title: seasonTitle(season.year),
      poster_url: artwork.sceneCover(season.episodes.at(-1)),
      user_data: scenesRollup(personal, season.episodes),
    });

  async function seasonDetail(ctx, contentId, studioId, year) {
    const { studio, loaded } = await seriesOrThrow(ctx, studioId);
    const season = seasonOf(loaded, year);
    const personal = await ctx.personal();
    return compact({
      ...seasonItem(studio, season, personal),
      content_id: contentId,
      type: 'season',
      status: 'continuing',
      genres: [],
      keywords: [],
      cast: [],
      crew: [],
      versions: [],
      subtitles: [],
      year: year || undefined,
      series_id: contentIds.series(studio.id),
      series_title: studio.name,
      backdrop_url: artwork.sceneBackdrop(season.episodes.at(-1)),
      user_state: studioUserState(
        personal,
        studio.id,
        season.episodes.map((scene) => lower(scene.id))
      ),
    });
  }

  get('/api/v2/catalog/items/:id', async (req, res, ctx) => {
    const contentId = String(req.params.id);
    const parsed = contentIds.parse(contentId);
    if (!parsed) throw new NotFound();
    if (parsed.type === 'movie' || parsed.type === 'episode')
      return res.json(await sceneDetail(ctx, contentId, parsed));
    if (parsed.type === 'series')
      return res.json(await seriesDetail(ctx, contentId, parsed.studioId));
    return res.json(await seasonDetail(ctx, contentId, parsed.studioId, parsed.year));
  });

  const seriesParam = (req) => {
    const parsed = contentIds.parse(String(req.params.id));
    if (parsed?.type !== 'series') throw new NotFound('The series was not found.');
    return parsed.studioId;
  };
  const seasonParam = (req) => {
    const raw = String(req.params.num);
    if (!/^\d{1,4}$/.test(raw)) throw new NotFound('The season was not found.');
    return Number(raw);
  };

  get('/api/v2/catalog/series/:id/seasons', async (req, res, ctx) => {
    const { studio, loaded } = await seriesOrThrow(ctx, seriesParam(req));
    const personal = await ctx.personal();
    res.json({
      items: loaded.seasons.map((season) => seasonItem(studio, season, personal)),
      page: { has_more: false },
    });
  });

  get('/api/v2/catalog/series/:id/seasons/:num', async (req, res, ctx) => {
    const studioId = seriesParam(req);
    const year = seasonParam(req);
    const { studio, loaded } = await seriesOrThrow(ctx, studioId);
    res.json(seasonItem(studio, seasonOf(loaded, year), await ctx.personal()));
  });

  get('/api/v2/catalog/series/:id/seasons/:num/episodes', async (req, res, ctx) => {
    const studioId = seriesParam(req);
    const year = seasonParam(req);
    const { loaded } = await seriesOrThrow(ctx, studioId);
    const season = seasonOf(loaded, year);
    const personal = await ctx.personal();
    const items = season.episodes.map((scene, index) => {
      const id = lower(scene.id);
      return compact({
        content_id: contentIds.episode(id),
        season_number: year,
        episode_number: index + 1,
        runtime: runtimeMinutes(scene.durationMs),
        title: text(scene.title) || 'Untitled',
        overview: text(scene.description),
        air_date: text(scene.releaseDate),
        still_url: artwork.sceneCover(scene),
        user_data: sceneRollup(personal, id, personal.progress.get(id)),
      });
    });
    res.json({ items, page: { has_more: false } });
  });

  get('/api/v2/catalog/people/:id', async (req, res, ctx) => {
    const requested = String(req.params.id);
    const performer = await performerById(ctx, requested);
    res.json(
      compact({
        id: requested,
        name: text(performer.name) || 'Unknown',
        bio: text(performer.description),
        photo_url: artwork.portrait(performer.id, performer.libraryId),
      })
    );
  });

  get('/api/v2/watch/:id', async (req, res, ctx) => {
    const contentId = String(req.params.id);
    const parsed = contentIds.parse(contentId);
    if (!parsed?.sceneId) throw new NotFound();
    const { detail, item, library } = await sceneById(ctx, parsed.sceneId);
    const renditions = renditionsOf(detail);
    const addedAt =
      siloInstant(detail.createdAt) ?? siloInstant(item.createdAt) ?? FALLBACK_INSTANT;
    const [resume, personal, fileIds, series] = await Promise.all([
      resumeOf(ctx, library.id, parsed.sceneId),
      ctx.personal(),
      fileIdsOf(renditions, lower(detail.id || parsed.sceneId), library.id),
      parsed.type === 'episode' ? seriesForScene(ctx, library, item) : null,
    ]);
    const year = releaseYear(item.releaseDate || detail.releaseDate);
    res.json(
      compact({
        content_id: contentId,
        type: parsed.type,
        title: text(detail.title) || text(item.title) || 'Untitled',
        year: year || undefined,
        overview: text(detail.description),
        versions: renditions.map((rendition, index) =>
          watchFileVersion(rendition, fileIds[index], addedAt)
        ),
        subtitles: [],
        user_data: sceneRollup(personal, parsed.sceneId, resume),
        series_id: series ? contentIds.series(series.id) : undefined,
        series_title: series?.name,
        season_number: series ? year : undefined,
      })
    );
  });

  // ---- favorites, watchlist, watched ----------------------------------------------------------------------------

  async function deleteResume(ctx, libraryId, sceneId, shared = {}) {
    try {
      await ctx.data.writeUserData(
        ctx.user,
        'resume',
        (generation) =>
          ctx.user.core.send(
            'DELETE',
            `/api/v1/libraries/${encodeURIComponent(libraryId)}/scenes/${encodeURIComponent(sceneId)}/resume`,
            { query: { clearGeneration: generation } }
          ),
        shared
      );
    } catch (error) {
      // No resume point (404) is the goal already.
      if (!(error instanceof CoreRequestError && error.status === 404)) throw error;
    }
  }

  get('/api/v2/favorites/:id', async (req, res, ctx) => {
    const itemId = String(req.params.id);
    const parsed = contentIds.parse(itemId);
    const personal = await ctx.personal();
    const favorite = parsed?.sceneId
      ? personal.favoriteScenes.get(parsed.sceneId)
      : parsed?.type === 'series'
        ? personal.favoriteStudios.get(parsed.studioId)
        : undefined;
    if (!favorite) return sendProblem(res, 404, 'not_found', 'The item is not a favorite.');
    return res.json({
      item_id: itemId,
      added_at: siloInstant(favorite.createdAt) ?? FALLBACK_INSTANT,
    });
  });

  async function setFavorite(ctx, itemId, wanted) {
    const parsed = contentIds.parse(itemId);
    if (parsed?.sceneId) {
      const item = await sceneItem(ctx, parsed.sceneId);
      await ctx.data.writeUserData(ctx.user, 'scene_favorites', (generation) =>
        ctx.user.core.send(
          wanted ? 'PUT' : 'DELETE',
          `/api/v1/libraries/${encodeURIComponent(lower(item.libraryId))}/scenes/${encodeURIComponent(parsed.sceneId)}/favorite`,
          { query: { clearGeneration: generation } }
        )
      );
    } else if (parsed?.type === 'series') {
      const { studio } = await studioById(ctx, parsed.studioId);
      await ctx.data.writeUserData(ctx.user, 'entity_favorites.studios', (generation) =>
        ctx.user.core.send(
          wanted ? 'PUT' : 'DELETE',
          `/api/v1/favorites/studios/${encodeURIComponent(studio.id)}`,
          {
            query: { clearGeneration: generation },
            ...(wanted ? { body: { name: studio.name.slice(0, 300) } } : {}),
          }
        )
      );
    } else {
      throw new NotFound();
    }
    ctx.data.forgetPersonal(ctx.user);
  }

  on('put', '/api/v2/favorites/:id', async (req, res, ctx) => {
    await setFavorite(ctx, String(req.params.id), true);
    res.status(204).end();
  });
  on('delete', '/api/v2/favorites/:id', async (req, res, ctx) => {
    try {
      await setFavorite(ctx, String(req.params.id), false);
    } catch (error) {
      if (!(error instanceof CoreRequestError && error.status === 404)) throw error;
    }
    res.status(204).end();
  });

  /** Apple's favorites list: `{ items, page }` over every favorite, newest first. */
  get('/api/v2/favorites', async (req, res, ctx) => {
    const page = await pageSegments(
      [
        listSegment(
          () => favoriteCards(ctx),
          async (cards) => cards
        ),
      ],
      {
        limit: pageLimit(req.query.limit),
        cursor: typeof req.query.cursor === 'string' ? req.query.cursor : '',
        now,
      }
    );
    res.json({ items: page.items, page: page.page });
  });

  // Velvet has no watchlist: accepted, changes nothing, lists are empty.
  on('put', '/api/v2/watchlist/:id', async (req, res) => res.status(204).end());
  on('delete', '/api/v2/watchlist/:id', async (req, res) => res.status(204).end());
  get('/api/v2/watchlist/:id', async (req, res) =>
    sendProblem(res, 404, 'not_found', 'The item is not on the watchlist.')
  );
  get('/api/v2/watchlist', async (req, res) => res.json({ items: [], page: { has_more: false } }));

  /** The scenes a watched change covers: one scene, a season's or a series' (at most BULK_WATCHED_MAX). */
  async function watchedScenes(ctx, itemId) {
    const parsed = contentIds.parse(itemId);
    if (parsed?.sceneId) return [await sceneItem(ctx, parsed.sceneId)];
    if (parsed?.type === 'series' || parsed?.type === 'season') {
      const { loaded } = await seriesOrThrow(ctx, parsed.studioId);
      const scenes =
        parsed.type === 'season' ? seasonOf(loaded, parsed.year).episodes : loaded.scenes;
      return scenes.slice(0, BULK_WATCHED_MAX);
    }
    throw new NotFound();
  }

  /** Records a full viewing; `clearResume` also removes the resume point. `shared`: one generations read. */
  async function markWatched(ctx, scene, shared, clearResume) {
    const sceneId = lower(scene.id);
    const durationSeconds = Math.round(Number(scene.durationMs) / 1000) || 0;
    const studio = list(scene.studios).find((entry) => text(entry?.id) && text(entry?.name));
    const ref = (entry) => ({ id: entry.id, name: text(entry.name).slice(0, 300) });
    await ctx.data.writeUserData(
      ctx.user,
      'history',
      (generation) =>
        ctx.user.core.send('PUT', `/api/v1/history/${encodeURIComponent(sceneId)}`, {
          query: { clearGeneration: generation },
          body: compact({
            plays: 1,
            watchedSeconds: durationSeconds,
            durationSeconds: durationSeconds || undefined,
            title: text(scene.title).slice(0, 300),
            studio: studio ? ref(studio) : undefined,
            performers: list(scene.performers)
              .filter((entry) => text(entry?.id) && text(entry?.name))
              .slice(0, 20)
              .map(ref),
            tags: list(scene.tags)
              .filter((entry) => text(entry?.id) && text(entry?.name))
              .slice(0, 30)
              .map(ref),
          }),
        }),
      shared
    );
    if (clearResume) await deleteResume(ctx, lower(scene.libraryId), sceneId, shared);
  }

  /** A batch touches resume points only where one is known (continue); a single item always. */
  async function resumeKnown(ctx, scenes) {
    if (scenes.length === 1) return () => true;
    const personal = await ctx.personal();
    return (scene) => personal.progress.has(lower(scene.id));
  }

  on('post', '/api/v2/watched/:id', async (req, res, ctx) => {
    const scenes = await watchedScenes(ctx, String(req.params.id));
    await ctx.data.setUnwatched(
      ctx.user,
      scenes.map((scene) => lower(scene.id)),
      false
    );
    const known = await resumeKnown(ctx, scenes);
    const shared = {};
    await mapLimit(scenes, 4, (scene) => markWatched(ctx, scene, shared, known(scene)));
    ctx.data.forgetPersonal(ctx.user);
    res.status(204).end();
  });

  on('delete', '/api/v2/watched/:id', async (req, res, ctx) => {
    const scenes = await watchedScenes(ctx, String(req.params.id));
    const known = await resumeKnown(ctx, scenes);
    const shared = {};
    await mapLimit(scenes.filter(known), 4, (scene) =>
      deleteResume(ctx, lower(scene.libraryId), lower(scene.id), shared)
    );
    await ctx.data.setUnwatched(
      ctx.user,
      scenes.map((scene) => lower(scene.id)),
      true
    );
    ctx.data.forgetPersonal(ctx.user);
    res.status(204).end();
  });
}
