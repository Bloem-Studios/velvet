import { isUuid } from './catalogData.js';
import { sceneCard, studioCard } from './catalogCards.js';

// Bloem: Silo's catalog pages (GET /api/v2/catalog, POST /api/v2/catalog/query) over Velvet (catalog.js).
//
// A query becomes an ordered list of segments, each a list with a known total: a library's scenes (Core's
// windowed scene list, offset + snapshot), a scene library's top studios as series (from the cached studio tree),
// or an in-memory list (favorites, history). A page walks the segments in order. The Silo cursor is opaque
// base64url JSON `{v, s, i, o, t}`: the snapshot time shared by every scene segment (so pages neither shift nor
// repeat while scenes are added), the segment index and offset to continue from, and the segment totals the first
// page found (so `total` stays put). Each next cursor is strictly further on than the last, so a cursor never
// repeats; `has_more` false comes without a cursor. `window_cursor` is the same walk without a position: with
// `seek=N` it jumps to the Nth item (Silo's explicit window jumps).

export const LIMIT_DEFAULT = 50;
export const LIMIT_MAX = 100;
const CURSOR_MAX = 2048;

export class CatalogInputError extends Error {
  constructor(code, detail) {
    super(detail);
    this.name = 'CatalogInputError';
    this.code = code;
  }
}

/** A page size 1–100; anything else is the default (lenient: never an error). */
export const pageLimit = (raw) => {
  const value =
    typeof raw === 'number'
      ? raw
      : typeof raw === 'string' && /^\d{1,4}$/.test(raw)
        ? Number(raw)
        : NaN;
  return Number.isSafeInteger(value) && value >= 1 ? Math.min(value, LIMIT_MAX) : LIMIT_DEFAULT;
};

const encode = (value) => Buffer.from(JSON.stringify(value), 'utf8').toString('base64url');

/** A cursor's state, or throws CatalogInputError('invalid_cursor'). */
export function decodeCursor(raw) {
  try {
    if (typeof raw !== 'string' || raw.length > CURSOR_MAX || !/^[A-Za-z0-9_-]+$/.test(raw))
      throw new Error();
    const state = JSON.parse(Buffer.from(raw, 'base64url').toString('utf8'));
    const totals = state?.t;
    if (
      state?.v !== 1 ||
      typeof state.s !== 'string' ||
      !Array.isArray(totals) ||
      !totals.every((total) => Number.isSafeInteger(total) && total >= 0) ||
      !(
        state.w === 1 ||
        (Number.isSafeInteger(state.i) &&
          state.i >= 0 &&
          Number.isSafeInteger(state.o) &&
          state.o >= 0)
      )
    ) {
      throw new Error();
    }
    return state;
  } catch {
    throw new CatalogInputError(
      'invalid_cursor',
      'The cursor is not valid. Reload from the first page.'
    );
  }
}

/** Silo's sort (`field`, `-field` or field + order) as `{ field, desc, given }`. */
export function parseSort(sort, order) {
  const raw = typeof sort === 'string' ? sort.trim() : '';
  if (!raw) return { field: '', desc: false, given: false };
  const desc = raw.startsWith('-') || String(order).toLowerCase() === 'desc';
  return { field: raw.replace(/^[-+]/, '').toLowerCase(), desc, given: true };
}

// Silo sort field → Core scene sort.
const SCENE_SORTS = Object.freeze({
  title: 'title',
  name: 'title',
  sort_title: 'title',
  added_at: 'created_at',
  created_at: 'created_at',
  date_added: 'created_at',
  year: 'release_date',
  release_date: 'release_date',
  premiere_date: 'release_date',
  runtime: 'duration',
  duration: 'duration',
});

/** The Core scene ordering for a Silo sort: `{ sort, direction, effective }`. */
export function sceneOrder(sort, hasSearch) {
  const core = SCENE_SORTS[sort.field];
  if (core) {
    return {
      query: { sort: core, direction: sort.desc ? 'desc' : 'asc' },
      effective: { field: sort.field, order: sort.desc ? 'desc' : 'asc' },
    };
  }
  if (hasSearch) {
    return {
      query: { sort: 'relevance', direction: 'desc' },
      effective: { field: 'relevance', order: 'desc' },
    };
  }
  return {
    query: { sort: 'created_at', direction: 'desc' },
    effective: { field: 'added_at', order: 'desc' },
  };
}

const STUDIO_SORTS = Object.freeze({
  title: (a, b) =>
    a.name.localeCompare(b.name, 'en', { sensitivity: 'base' }) || (a.id < b.id ? -1 : 1),
  added_at: (a, b) =>
    a.createdAt < b.createdAt ? -1 : a.createdAt > b.createdAt ? 1 : a.id < b.id ? -1 : 1,
});

/** Sorts top studios for a Silo sort (title by default; added_at; anything else by title). */
export function sortStudios(studios, sort) {
  const field = sort.field === 'added_at' || sort.field === 'created_at' ? 'added_at' : 'title';
  const compare = STUDIO_SORTS[field];
  const sorted = studios.slice().sort(compare);
  if (sort.given && sort.desc) sorted.reverse();
  return { studios: sorted, effective: { field, order: sort.given && sort.desc ? 'desc' : 'asc' } };
}

/**
 * A library's scenes as a segment. `base` is the Core query (filters, search, ordering); `toCards(items)` the
 * card builder.
 */
export function scenesSegment(data, user, library, base, toCards) {
  return {
    async fetch(offset, limit, snapshot) {
      const page = await data.listScenes(user, library.id, { ...base, offset, limit, snapshot });
      return { items: await toCards(page.items), total: page.total };
    },
  };
}

/** An in-memory list as a segment: `load()` gives every entry once; `toCards(slice)` builds the page's cards. */
export function listSegment(load, toCards) {
  let loaded;
  const all = () => (loaded ??= Promise.resolve().then(load));
  return {
    async fetch(offset, limit) {
      const entries = await all();
      return { items: await toCards(entries.slice(offset, offset + limit)), total: entries.length };
    },
  };
}

/**
 * One page over the segments: `{ items, page, total, total_exact, window_cursor }`. `cursor` is the Silo cursor
 * ('' for the first page), `seek` an item index to jump to with a window cursor.
 */
export async function pageSegments(segments, { limit, cursor, seek, now }) {
  let state;
  let totals;
  let snapshot;
  let index = 0;
  let offset = 0;
  const firstItems = new Map();
  if (cursor) {
    state = decodeCursor(cursor);
    if (state.t.length !== segments.length) {
      throw new CatalogInputError(
        'invalid_cursor',
        'The cursor belongs to another query. Reload from the first page.'
      );
    }
    totals = state.t.slice();
    snapshot = state.s;
    if (state.w === 1) {
      let position = Number.isSafeInteger(seek) && seek > 0 ? seek : 0;
      while (index < segments.length && position >= totals[index]) {
        position -= totals[index];
        index += 1;
      }
      offset = index < segments.length ? position : 0;
    } else {
      index = state.i;
      offset = state.o;
    }
  } else {
    snapshot = new Date(now()).toISOString();
    // The first page reads every segment's head at once: the totals for `total`, and the items to fill from.
    const heads = await Promise.all(segments.map((segment) => segment.fetch(0, limit, snapshot)));
    totals = heads.map((head) => head.total);
    heads.forEach((head, i) => firstItems.set(i, head.items));
  }

  const items = [];
  while (items.length < limit && index < segments.length) {
    if (offset >= totals[index]) {
      index += 1;
      offset = 0;
      continue;
    }
    const want = limit - items.length;
    let got;
    if (offset === 0 && firstItems.has(index)) {
      got = firstItems.get(index).slice(0, want);
    } else {
      got = (await segments[index].fetch(offset, want, snapshot)).items;
    }
    if (got.length === 0) {
      // The list shrank under us: go on with the next segment rather than repeat this position.
      index += 1;
      offset = 0;
      continue;
    }
    items.push(...got);
    offset += got.length;
  }
  while (index < segments.length && offset >= totals[index]) {
    index += 1;
    offset = 0;
  }
  const hasMore = index < segments.length;
  const total = totals.reduce((sum, value) => sum + value, 0);
  return {
    items,
    page: hasMore
      ? {
          has_more: true,
          next_cursor: encode({ v: 1, s: snapshot, i: index, o: offset, t: totals }),
        }
      : { has_more: false },
    total,
    total_exact: true,
    window_cursor: encode({ v: 1, s: snapshot, w: 1, t: totals }),
  };
}

const TYPE_ALIASES = Object.freeze({
  movie: 'movie',
  movies: 'movie',
  film: 'movie',
  series: 'series',
  show: 'series',
  shows: 'series',
  tv: 'series',
  episode: 'episode',
  episodes: 'episode',
});

/** Silo's `type`: 'movie' | 'series' | 'episode', '' for none, 'other' for media Velvet has none of. */
export const mediaType = (raw) => {
  const value = typeof raw === 'string' ? raw.trim().toLowerCase() : '';
  if (!value) return '';
  return TYPE_ALIASES[value] ?? 'other';
};

/**
 * The segments for `source=query` (browse and search) over the given libraries: in a movie library its scenes
 * (movies); in a scene library its top studios (series) when browsing, or with a search the studios whose name
 * matches and then the matching scenes (episodes, or movies when they have no studio).
 */
export async function querySegments(ctx, libraries, { q, type, sort }) {
  const { data, user } = ctx;
  const search = typeof q === 'string' ? q.trim().slice(0, 500) : '';
  const settings = await data.visualSettings(user);
  const filter = data.sceneFilterQuery(settings);
  const order = sceneOrder(sort, Boolean(search));
  const segments = [];
  // A search across libraries lists the studios whose name matches first, then the scene libraries' matching
  // scenes (matched through performer, studio and tag names too, where a person search belongs), then the movie
  // libraries' (2026-12-01: "riley reid" put weak Softcore matches above her Scenes episodes). A fixed order, so
  // paging stays stable.
  const studioSegments = [];
  const sceneSegments = [];
  const movieSegments = [];
  let effective = order.effective;
  for (const library of libraries) {
    if (library.role === 'movies') {
      if (type && type !== 'movie') continue;
      (search ? movieSegments : segments).push(
        scenesSegment(
          data,
          user,
          library,
          { ...filter, ...order.query, search: search || undefined },
          (items) => ctx.sceneCards(library, items)
        )
      );
      continue;
    }
    if (type === 'movie') continue;
    if (type !== 'episode') {
      const ordered = sortStudios([], sort);
      if (!search) effective = ordered.effective;
      (search ? studioSegments : segments).push(
        listSegment(
          async () => {
            const tree = await data.studioTree(user, library.id);
            const needle = search.toLowerCase();
            const kept = tree
              .tops()
              .filter((studio) => tree.rolledCount(studio.id) > 0)
              .filter((studio) => !settings.exclude.studios.includes(studio.id))
              .filter((studio) => !needle || studio.name.toLowerCase().includes(needle));
            return sortStudios(kept, sort).studios;
          },
          async (studios) => {
            const personal = await ctx.personal();
            return studios.map((studio) => studioCard(studio, { personal, artwork: ctx.artwork }));
          }
        )
      );
    }
    if (search && type !== 'series') {
      sceneSegments.push(
        scenesSegment(data, user, library, { ...filter, ...order.query, search }, (items) =>
          ctx.sceneCards(library, items)
        )
      );
    }
  }
  segments.push(...studioSegments, ...sceneSegments, ...movieSegments);
  return { segments, effective };
}

/** Cards for scene list items of mixed libraries (favorites, history, continue): one card per known scene. */
export async function mixedSceneCards(ctx, scenes, extras = () => undefined) {
  const libraries = await ctx.data.listLibraries(ctx.user);
  const byId = new Map(libraries.map((library) => [library.id, library]));
  const personal = await ctx.personal();
  const trees = new Map();
  for (const scene of scenes) {
    const library = byId.get(String(scene?.libraryId).toLowerCase());
    if (library?.role === 'series' && !trees.has(library.id)) trees.set(library.id, null);
  }
  await Promise.all(
    [...trees.keys()].map(async (libraryId) =>
      trees.set(libraryId, await ctx.data.studioTree(ctx.user, libraryId))
    )
  );
  const cards = [];
  for (const scene of scenes) {
    if (!isUuid(scene?.id)) continue;
    const library = byId.get(String(scene.libraryId).toLowerCase());
    if (!library) continue;
    const series =
      library.role === 'series' ? ctx.data.seriesOfScene(trees.get(library.id), scene) : null;
    cards.push(
      sceneCard(scene, {
        role: library.role,
        series,
        personal,
        artwork: ctx.artwork,
        ...(extras(scene) ?? {}),
      })
    );
  }
  return cards;
}
