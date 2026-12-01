import { CoreRequestError } from './userCore.js';

// Bloem: what the Silo client catalog (catalog.js) reads from Velvet Core as the signed-in user (userCore.js), with
// short caches so a page of cards never costs a Core call per card:
// - the user's libraries and each one's Silo role (movie library, or scene library whose studios are series);
// - the user's web visual settings (content category, blocked scenes/performers/studios/tags), applied to scene
//   lists as Core's `category=` and `exclude*Id=` (Core leaves both to the client);
// - each scene library's studio tree (every studio with its parent), so a subsidiary rolls up into its top studio;
// - the user's personal state (scene and studio favorites, viewing history, continue watching), for user_state;
// - a series' scenes (its top studio and every subsidiary, one Core query per studio because Core's studioId
//   filter is exact), grouped into seasons by release year.
// Docs: docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md, docs/bloem/silo-client-velvet-notes.md.

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export const isUuid = (value) => typeof value === 'string' && UUID.test(value);

export const LIBRARIES_TTL_MS = 60_000;
export const SETTINGS_TTL_MS = 60_000;
export const STUDIO_TREE_TTL_MS = 10 * 60_000;
export const PERSONAL_TTL_MS = 30_000;
export const SERIES_TTL_MS = 2 * 60_000;
/** Core's caps on scene-list exclusions (catalog.go). */
export const EXCLUDE_LIMITS = Object.freeze({ scenes: 200, performers: 50, studios: 50, tags: 50 });
/** A series reads at most this many scenes (newest first); older ones are left out. */
export const SERIES_SCENE_CAP = 5000;
const STUDIO_PAGE = 500;
const STUDIO_PAGES_MAX = 40;
const SCENE_PAGE = 200;
const FAVORITE_PAGES_MAX = 5;
const SUMMARY_BATCH = 50;
const CONTENT_CATEGORIES = new Set(['straight', 'gay', 'trans']);
// A history entry counts as watched from this share of the scene (the façade's mark-watched writes the whole).
export const WATCHED_SHARE = 0.9;
const UNWATCHED_PREFIX = 'bloem:silo:unwatched:';
const UNWATCHED_TTL_SECONDS = 365 * 24 * 3600;
const UNWATCHED_MAX = 2000;

/** A small in-memory cache with per-entry expiry and a size bound; concurrent loads of one key share a promise. */
export function createTtlCache({ now = Date.now, max = 1000 } = {}) {
  const entries = new Map();
  const prune = () => {
    while (entries.size > max) entries.delete(entries.keys().next().value);
  };
  return {
    async wrap(key, ttlMs, load) {
      if (key === null) return load();
      const hit = entries.get(key);
      if (hit && hit.expiresAt > now()) return hit.promise;
      const entry = { expiresAt: now() + ttlMs, promise: Promise.resolve().then(load) };
      entries.set(key, entry);
      prune();
      entry.promise.catch(() => {
        if (entries.get(key) === entry) entries.delete(key);
      });
      return entry.promise;
    },
    deletePrefix(prefix) {
      for (const key of [...entries.keys()]) if (key.startsWith(prefix)) entries.delete(key);
    },
    clear: () => entries.clear(),
  };
}

/** Runs `fn` over `items` with at most `limit` at a time; results keep the input order. */
export async function mapLimit(items, limit, fn) {
  const results = new Array(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const index = next;
      next += 1;
      results[index] = await fn(items[index], index);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return results;
}

/** The release year of `YYYY-MM-DD`, or 0. */
export const releaseYear = (value) => {
  const match = typeof value === 'string' ? /^(\d{4})-\d{2}-\d{2}$/.exec(value) : null;
  const year = match ? Number(match[1]) : 0;
  return year >= 1 && year <= 9999 ? year : 0;
};

const text = (value) => (typeof value === 'string' ? value : '');
const list = (value) => (Array.isArray(value) ? value : []);
const byText = (a, b) => (a < b ? -1 : a > b ? 1 : 0);

/** A user-data read that Core cannot serve (no user-data plugin, an old one) is empty, not an outage. */
const userDataFallback = (error, fallback) => {
  if (error instanceof CoreRequestError) return fallback;
  if (error?.name === 'CoreUnavailableError' && error.status === 503) return fallback;
  throw error;
};

/**
 * `createCatalogData({ ids, libraries, store, now })`. Every read takes a `user`: `{ core, key }` (core =
 * req.siloUser.core, key = a stable per-account cache key or null for no caching).
 */
export function createCatalogData({
  ids,
  libraries: roles = {},
  store,
  now = Date.now,
  cache: given,
} = {}) {
  const cache = given ?? createTtlCache({ now });
  const movieIds = new Set((roles.movieLibraryIds ?? []).map((id) => String(id).toLowerCase()));
  const vrIds = new Set((roles.vrLibraryIds ?? []).map((id) => String(id).toLowerCase()));
  const userKey = (user, name) => (user.key ? `u:${user.key}:${name}` : null);

  /** Movie libraries' scenes are movies; every other library is a scene library (studios are series). */
  const roleOf = (libraryId) =>
    movieIds.has(String(libraryId).toLowerCase()) ? 'movies' : 'series';

  /** The user's libraries in Core's order: `{ id, name, role, decimal, isVr }`. */
  function listLibraries(user) {
    return cache.wrap(userKey(user, 'libraries'), LIBRARIES_TTL_MS, async () => {
      const body = await user.core.send('GET', '/api/v1/libraries', { query: { limit: 200 } });
      const items = list(body?.items).filter((item) => isUuid(item?.id));
      return Promise.all(
        items.map(async (item) => ({
          id: item.id.toLowerCase(),
          name: text(item.name) || 'Library',
          role: roleOf(item.id),
          isVr: vrIds.has(item.id.toLowerCase()),
          decimal: await ids.toDecimal('library', item.id.toLowerCase()),
        }))
      );
    });
  }

  /** The library for a Silo decimal library id, or null. */
  async function libraryByDecimal(user, decimal) {
    if (typeof decimal !== 'string' || !decimal) return null;
    const uuid = await ids.fromDecimal('library', decimal);
    if (!uuid) return null;
    const all = await listLibraries(user);
    return all.find((library) => library.id === uuid.toLowerCase()) ?? null;
  }

  async function libraryById(user, libraryId) {
    const all = await listLibraries(user);
    return all.find((library) => library.id === String(libraryId).toLowerCase()) ?? null;
  }

  /**
   * The user's web visual settings that hide content: `{ category, exclude: { scenes, performers, studios, tags } }`
   * (id arrays). Missing or unreadable settings hide nothing.
   */
  function visualSettings(user) {
    return cache.wrap(userKey(user, 'visual'), SETTINGS_TTL_MS, async () => {
      const empty = {
        category: null,
        exclude: { scenes: [], performers: [], studios: [], tags: [] },
      };
      let answer;
      try {
        answer = await user.core.json('GET', '/api/v1/user-settings/visual');
      } catch (error) {
        return userDataFallback(error, empty);
      }
      if (answer.status !== 200 || !answer.body || typeof answer.body !== 'object') return empty;
      const value =
        answer.body.value && typeof answer.body.value === 'object' ? answer.body.value : {};
      const excluded =
        value.excludedEntities && typeof value.excludedEntities === 'object'
          ? value.excludedEntities
          : {};
      const idsOf = (name) => [
        ...new Set(
          list(excluded[name])
            .map((entry) => entry?.id)
            .filter(isUuid)
            .map((id) => id.toLowerCase())
        ),
      ];
      return {
        category: CONTENT_CATEGORIES.has(value.contentCategory) ? value.contentCategory : null,
        exclude: {
          scenes: idsOf('scenes'),
          performers: idsOf('performers'),
          studios: idsOf('studios'),
          tags: idsOf('tags'),
        },
      };
    });
  }

  /** Core scene-list parameters for the settings (exclusions capped at Core's limits). */
  const sceneFilterQuery = (settings) => ({
    category: settings.category ?? undefined,
    excludeSceneId: settings.exclude.scenes.slice(0, EXCLUDE_LIMITS.scenes),
    excludePerformerId: settings.exclude.performers.slice(0, EXCLUDE_LIMITS.performers),
    excludeStudioId: settings.exclude.studios.slice(0, EXCLUDE_LIMITS.studios),
    excludeTagId: settings.exclude.tags.slice(0, EXCLUDE_LIMITS.tags),
  });

  /** True when a scene list item is one the settings hide (for lists Core cannot filter: continue, favorites). */
  const sceneHidden = (settings, scene) => {
    const { exclude } = settings;
    const has = (ids, entries) =>
      list(entries).some((entry) => ids.includes(String(entry?.id).toLowerCase()));
    return (
      exclude.scenes.includes(String(scene?.id).toLowerCase()) ||
      has(exclude.studios, scene?.studios) ||
      has(exclude.performers, scene?.performers) ||
      has(exclude.tags, scene?.tags)
    );
  };

  /** One page of a library's scenes: `{ items, total, snapshot }`. */
  async function listScenes(user, libraryId, query) {
    const body = await user.core.send(
      'GET',
      `/api/v1/libraries/${encodeURIComponent(libraryId)}/scenes`,
      {
        query,
      }
    );
    return {
      items: list(body?.items),
      total: Number.isSafeInteger(body?.total) ? body.total : list(body?.items).length,
      snapshot: typeof body?.snapshot === 'string' ? body.snapshot : null,
    };
  }

  /** Scene list items by id across the user's libraries (Core summaries, 50 a call): Map id → item. */
  async function sceneSummaries(user, sceneIds) {
    const wanted = [...new Set(sceneIds.filter(isUuid).map((id) => id.toLowerCase()))];
    const found = new Map();
    const batches = [];
    for (let i = 0; i < wanted.length; i += SUMMARY_BATCH)
      batches.push(wanted.slice(i, i + SUMMARY_BATCH));
    await mapLimit(batches, 4, async (batch) => {
      const body = await user.core.send('GET', '/api/v1/scenes/summaries', {
        query: { ids: batch.join(',') },
      });
      for (const entry of list(body?.items)) {
        const scene = entry?.scene;
        if (scene && isUuid(scene.id)) {
          found.set(String(entry.requestedId ?? scene.id).toLowerCase(), scene);
          found.set(scene.id.toLowerCase(), scene);
        }
      }
    });
    return found;
  }

  /**
   * A scene library's studios: `{ byId: Map(id → studio), top(id), descendants(topId), rolledCount(topId),
   * tops() }`. Studio: `{ id, name, description, parentId, sceneCount, createdAt, libraryId }`. Shared by every
   * user (the directory is read without per-user filters).
   */
  function studioTree(user, libraryId) {
    return cache.wrap(`studios:${libraryId}`, STUDIO_TREE_TTL_MS, async () => {
      const byId = new Map();
      let cursor;
      for (let page = 0; page < STUDIO_PAGES_MAX; page += 1) {
        const body = await user.core.send(
          'GET',
          `/api/v1/libraries/${encodeURIComponent(libraryId)}/entity-directory`,
          { query: { kind: 'studio', sort: 'name', direction: 'asc', limit: STUDIO_PAGE, cursor } }
        );
        for (const item of list(body?.items)) {
          if (!isUuid(item?.id)) continue;
          byId.set(item.id.toLowerCase(), {
            id: item.id.toLowerCase(),
            name: text(item.name) || 'Studio',
            description: text(item.description),
            parentId: isUuid(item.parentId) ? item.parentId.toLowerCase() : null,
            sceneCount: Number.isSafeInteger(item.sceneCount) ? item.sceneCount : 0,
            createdAt: text(item.createdAt),
            libraryId,
          });
        }
        cursor =
          typeof body?.nextCursor === 'string' && body.nextCursor ? body.nextCursor : undefined;
        if (!cursor) break;
      }
      const children = new Map();
      for (const studio of byId.values()) {
        if (studio.parentId && byId.has(studio.parentId)) {
          if (!children.has(studio.parentId)) children.set(studio.parentId, []);
          children.get(studio.parentId).push(studio.id);
        }
      }
      const top = (id) => {
        let current = String(id).toLowerCase();
        const seen = new Set();
        while (
          byId.get(current)?.parentId &&
          byId.has(byId.get(current).parentId) &&
          !seen.has(current)
        ) {
          seen.add(current);
          current = byId.get(current).parentId;
        }
        return current;
      };
      const descendants = (rootId) => {
        const root = String(rootId).toLowerCase();
        const out = [root];
        const seen = new Set(out);
        for (let i = 0; i < out.length; i += 1) {
          for (const child of children.get(out[i]) ?? []) {
            if (!seen.has(child)) {
              seen.add(child);
              out.push(child);
            }
          }
        }
        return out;
      };
      const rolledCount = (rootId) =>
        descendants(rootId).reduce((sum, id) => sum + (byId.get(id)?.sceneCount ?? 0), 0);
      const tops = () =>
        [...byId.values()].filter((studio) => !studio.parentId || !byId.has(studio.parentId));
      return { byId, top, descendants, rolledCount, tops };
    });
  }

  /** A studio's top studio `{ id, name }` from a scene list item's first studio, or null (no studio). */
  function seriesOfScene(tree, scene) {
    const first = list(scene?.studios).find((studio) => isUuid(studio?.id));
    if (!first) return null;
    const topId = tree ? tree.top(first.id) : first.id.toLowerCase();
    const topStudio = tree?.byId.get(topId);
    return { id: topId, name: topStudio?.name ?? (text(first.name) || 'Studio') };
  }

  async function readUnwatched(user) {
    if (!user.key || !store) return {};
    try {
      const value = await store.get(`${UNWATCHED_PREFIX}${user.key}`);
      return value && typeof value === 'object' && !Array.isArray(value) ? value : {};
    } catch {
      return {};
    }
  }

  /**
   * Marks scenes unwatched (true) or clears that mark (false). Velvet's history cannot forget one scene, so the
   * façade keeps, per account, the time a scene was marked unwatched; a history entry from before it is ignored.
   */
  async function setUnwatched(user, sceneIds, unwatched) {
    if (!user.key || !store || sceneIds.length === 0) return;
    const current = await readUnwatched(user);
    for (const id of sceneIds) {
      if (unwatched) current[id] = now();
      else delete current[id];
    }
    const kept = Object.entries(current)
      .sort((a, b) => b[1] - a[1])
      .slice(0, UNWATCHED_MAX);
    await store.set(
      `${UNWATCHED_PREFIX}${user.key}`,
      Object.fromEntries(kept),
      UNWATCHED_TTL_SECONDS
    );
  }

  /**
   * The user's personal state: `{ favoriteScenes: Map(id → {createdAt, scene}), favoriteStudios: Map(id →
   * {createdAt, name}), history: [entry], played: Set(sceneId), progress: Map(id → {positionMs, durationMs,
   * updatedAt, scene}) }`. Reads Velvet's favorites (≤ 1000), studio favorites, history (newest 100) and continue.
   */
  function personalState(user) {
    return cache.wrap(userKey(user, 'personal'), PERSONAL_TTL_MS, async () => {
      const favoriteScenesTask = (async () => {
        const out = [];
        let cursor;
        for (let page = 0; page < FAVORITE_PAGES_MAX; page += 1) {
          const body = await user.core.send('GET', '/api/v1/favorites', {
            query: { limit: 200, cursor },
          });
          out.push(...list(body?.items));
          cursor =
            typeof body?.nextCursor === 'string' && body.nextCursor ? body.nextCursor : undefined;
          if (!cursor) break;
        }
        return out;
      })().catch((error) => userDataFallback(error, []));
      const favoriteStudiosTask = user.core
        .send('GET', '/api/v1/favorites/studios')
        .then((body) => list(body?.items))
        .catch((error) => userDataFallback(error, []));
      const historyTask = user.core
        .send('GET', '/api/v1/history')
        .then((body) => list(body?.items))
        .catch((error) => userDataFallback(error, []));
      const continueTask = user.core
        .send('GET', '/api/v1/continue', { query: { limit: 50 } })
        .then((body) => list(body?.items))
        .catch((error) => userDataFallback(error, []));
      const [favorites, studios, history, progressItems, unwatched] = await Promise.all([
        favoriteScenesTask,
        favoriteStudiosTask,
        historyTask,
        continueTask,
        readUnwatched(user),
      ]);
      const favoriteScenes = new Map();
      for (const item of favorites) {
        if (isUuid(item?.scene?.id)) {
          favoriteScenes.set(item.scene.id.toLowerCase(), {
            createdAt: text(item.createdAt),
            scene: item.scene,
          });
        }
      }
      const favoriteStudios = new Map();
      for (const item of studios) {
        if (isUuid(item?.id)) {
          favoriteStudios.set(item.id.toLowerCase(), {
            createdAt: text(item.createdAt),
            name: text(item.name),
          });
        }
      }
      const played = new Set();
      const entries = [];
      for (const entry of history) {
        if (!isUuid(entry?.sceneId)) continue;
        const id = entry.sceneId.toLowerCase();
        entries.push(entry);
        const duration = Number(entry.durationSeconds) || 0;
        const watched = Number(entry.watchedSeconds) || 0;
        const finished =
          Number(entry.playCount) > 0 &&
          (duration > 0 ? watched >= duration * WATCHED_SHARE : watched > 0);
        const viewedAt = Date.parse(entry.viewedAt);
        const unmarkedAt = unwatched[id];
        if (finished && !(Number.isFinite(unmarkedAt) && !(viewedAt > unmarkedAt))) played.add(id);
      }
      const progress = new Map();
      for (const item of progressItems) {
        if (isUuid(item?.scene?.id)) progress.set(item.scene.id.toLowerCase(), item);
      }
      return { favoriteScenes, favoriteStudios, history: entries, played, progress };
    });
  }

  const forgetPersonal = (user) => {
    if (user.key) cache.deletePrefix(`u:${user.key}:personal`);
  };

  /** The account's clear generations (GET /api/v1/user-data), never cached: a write needs the current ones. */
  async function clearGenerations(user) {
    const body = await user.core.send('GET', '/api/v1/user-data');
    const generations = body?.clearGenerations;
    return generations && typeof generations === 'object' ? generations : {};
  }

  /**
   * A user-data write needing a clear generation (`category`): reads the generations (or reuses `shared.current`,
   * one read for a whole batch of writes), writes, and on 409 user_data_erased (a clear in between) reads them
   * again and retries once.
   */
  async function writeUserData(user, category, write, shared = {}) {
    for (let attempt = 0; ; attempt += 1) {
      if (attempt > 0 || !shared.current) shared.current = clearGenerations(user);
      const generations = await shared.current;
      const generation = Number.isSafeInteger(generations[category]) ? generations[category] : 0;
      try {
        return await write(String(generation));
      } catch (error) {
        if (attempt === 0 && error instanceof CoreRequestError && error.status === 409) continue;
        throw error;
      }
    }
  }

  /**
   * A series' scenes: the top studio's and every subsidiary's, merged, newest first, at most SERIES_SCENE_CAP,
   * with the user's content filters. `{ studio, scenes, seasons: [{ year, episodes: [scene] (oldest first) }] }`
   * (seasons newest first, year 0 = unknown last), or null when the studio is unknown.
   */
  function seriesScenes(user, libraryId, studioId) {
    const id = String(studioId).toLowerCase();
    return cache.wrap(userKey(user, `series:${libraryId}:${id}`), SERIES_TTL_MS, async () => {
      const [tree, settings] = await Promise.all([
        studioTree(user, libraryId),
        visualSettings(user),
      ]);
      const studio = tree.byId.get(id);
      if (!studio) return null;
      const filter = sceneFilterQuery(settings);
      const snapshot = new Date(now()).toISOString();
      const merged = new Map();
      await mapLimit(tree.descendants(id), 4, async (memberId) => {
        for (let offset = 0; offset < SERIES_SCENE_CAP; offset += SCENE_PAGE) {
          const page = await listScenes(user, libraryId, {
            ...filter,
            studioId: memberId,
            sort: 'release_date',
            direction: 'desc',
            limit: SCENE_PAGE,
            offset,
            snapshot,
          });
          for (const scene of page.items)
            if (isUuid(scene?.id)) merged.set(scene.id.toLowerCase(), scene);
          if (page.items.length < SCENE_PAGE || offset + page.items.length >= page.total) break;
        }
      });
      const releaseKey = (scene) =>
        `${text(scene.releaseDate) || '0000-00-00'}|${text(scene.createdAt)}|${scene.id}`;
      const scenes = [...merged.values()]
        .sort((a, b) => byText(releaseKey(b), releaseKey(a)))
        .slice(0, SERIES_SCENE_CAP);
      const byYear = new Map();
      for (const scene of scenes) {
        const year = releaseYear(scene.releaseDate);
        if (!byYear.has(year)) byYear.set(year, []);
        byYear.get(year).push(scene);
      }
      const seasons = [...byYear.entries()]
        .sort((a, b) => (a[0] === 0 ? 1 : b[0] === 0 ? -1 : b[0] - a[0]))
        .map(([year, episodes]) => ({ year, episodes: episodes.slice().reverse() }));
      return { studio, scenes, seasons };
    });
  }

  return {
    cache,
    roleOf,
    listLibraries,
    libraryByDecimal,
    libraryById,
    visualSettings,
    sceneFilterQuery,
    sceneHidden,
    listScenes,
    sceneSummaries,
    studioTree,
    seriesOfScene,
    personalState,
    forgetPersonal,
    setUnwatched,
    writeUserData,
    seriesScenes,
  };
}
