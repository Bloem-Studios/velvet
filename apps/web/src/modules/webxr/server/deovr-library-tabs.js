/**
 * The DeoVR library: named groups ("scenes") of DeoVR's short entries.
 *
 * DeoVR documents only one kind of list entry: a video whose `video_url` returns that video's
 * JSON. It documents no paging, no "next" link and no list that opens another list. So every
 * group here holds videos only, and the library is flat: the scene lists, the owner's lists, and a
 * bounded set of studio, performer, category and playlist groups, each its own tab.
 *
 * The rest of the library is reached the way DeoVR documents for any selection: its own URL,
 * opened from a `deovr://<url>` deep link or typed into DeoVR's browser. Each list has numbered
 * pages, `/deovr/browse/<list>/<page>`, `/deovr/studio/<id>/<page>` and so on; see
 * docs/deovr-api-reference.md.
 *
 * DeoVR is a VR player, so its main lists hold VR scenes and flat scenes have a "2D" tab. A
 * `?video=vr|flat` choice narrows every list to that type instead.
 *
 * Personal groups come from the player owner's user data through Core (`owner.json`), read with
 * the player credential: Favorites and Playlists whenever Core holds user data, and the
 * history-based Continue Watching, Recently Watched and Most Played only while the owner's
 * personalization is on (the `preferences` setting `recommendationMode` is not `off`).
 */
import { deovrListable, toDeoVRLazyEntry } from './deovr-transform.js';

export const DEOVR_PAGE_SIZE = 100;
// Bounds of the entity and playlist groups on the library page.
export const DEOVR_GROUP_SIZE = 40;
export const DEOVR_ENTITY_GROUPS = 8;
export const DEOVR_PLAYLIST_GROUPS = 10;
export const DEOVR_MAX_PAGE = 500;
// Recently Watched and Most Played use the owner's newest history entries, at most this many.
export const DEOVR_HISTORY_LIMIT = 100;
// How many pages of an owner list (favorites, continue) a numbered page walks at most; a page
// past it is empty, never a repeat of the last one.
const OWNER_MAX_PAGE = 50;
const CORE_READ_CONCURRENCY = 8;

// Scene lists with numbered pages: their tab name and Core query. A list's video type is the
// requested one, else its default.
const SCENE_LISTS = {
  recent: { name: 'Recently Added', sort: 'created_at', video: 'vr' },
  latest: { name: 'Latest Releases', sort: 'release_date', video: 'vr' },
  flat: { name: '2D', sort: 'created_at', video: 'flat' },
};

const ENTITY_FILTERS = { studio: 'studioId', performer: 'performerId', tag: 'tagId' };
const ENTITY_LABELS = { studio: 'Studio', performer: 'Performer', tag: 'Category' };

const quietly = async (read) => {
  try {
    return await read();
  } catch {
    return null;
  }
};

async function mapLimited(values, limit, mapper) {
  const results = new Array(values.length);
  let next = 0;
  await Promise.all(
    Array.from({ length: Math.min(limit, values.length) }, async () => {
      while (next < values.length) {
        const index = next;
        next += 1;
        results[index] = await mapper(values[index], index);
      }
    })
  );
  return results;
}

/**
 * Remembers the Core cursor that starts each numbered page of a list, so page N costs one read
 * once page N-1 was read, and at most a walk from the nearest known page otherwise.
 */
export function createDeoVRPageCursors({ maxLists = 500 } = {}) {
  const lists = new Map();
  return {
    get(key, page) {
      return lists.get(key)?.[page];
    },
    nearest(key, page) {
      const cursors = lists.get(key) || [];
      for (let known = Math.min(page, cursors.length - 1); known >= 1; known -= 1) {
        if (cursors[known] !== undefined) return [known, cursors[known]];
      }
      return [1, ''];
    },
    set(key, page, cursor) {
      if (!lists.has(key)) {
        if (lists.size >= maxLists) lists.delete(lists.keys().next().value);
        lists.set(key, []);
      }
      lists.get(key)[page] = cursor;
    },
  };
}

export function createDeoVRLibrary({
  catalog,
  owner = null,
  access,
  baseUrl = '',
  video = '',
  cursors = createDeoVRPageCursors(),
  pageSize = DEOVR_PAGE_SIZE,
  groupSize = DEOVR_GROUP_SIZE,
  entityGroups = DEOVR_ENTITY_GROUPS,
  playlistGroups = DEOVR_PLAYLIST_GROUPS,
}) {
  const base = String(baseUrl || '').replace(/\/$/, '');
  const chosenVideo = video === 'vr' || video === 'flat' ? video : '';
  const lazy = (item) => toDeoVRLazyEntry(item, { access, baseUrl: base });
  // Scenes DeoVR cannot show (only cubemap presentations) are left out of every list.
  const entries = (items) => items.filter(deovrListable).map(lazy);
  const ownerJson = (path) => (owner ? quietly(() => owner.json(path)) : Promise.resolve(null));

  // Page `page` (1-based) of a Core scene list: one read, plus a walk from the nearest page
  // whose cursor is known.
  const scenePage = async (key, query, page = 1) => {
    const number = Math.max(1, Number(page) || 1);
    // Past the last numbered page there is nothing, rather than the last page again.
    if (number > DEOVR_MAX_PAGE) return [];
    let [at, cursor] = number === 1 ? [1, ''] : cursors.nearest(key, number);
    for (;;) {
      const result = await catalog.listScenePage({ ...query, limit: pageSize, cursor });
      if (result.nextCursor) cursors.set(key, at + 1, result.nextCursor);
      if (at === number) return result.items;
      if (!result.nextCursor) return [];
      at += 1;
      cursor = result.nextCursor;
    }
  };

  const sceneListQuery = (key) => ({
    sort: SCENE_LISTS[key].sort,
    video: chosenVideo || SCENE_LISTS[key].video,
  });

  const sceneList = async (key, page = 1) => ({
    name: page > 1 ? `${SCENE_LISTS[key].name} (page ${page})` : SCENE_LISTS[key].name,
    list: entries(await scenePage(`${key}|${chosenVideo}`, sceneListQuery(key), page)),
  });

  const personalizationOn = async () => {
    const settings = await ownerJson('/api/v1/user-settings/preferences');
    const mode = settings?.value?.recommendationMode;
    return Boolean(mode) && mode !== 'off';
  };

  // Scenes by id through the batched browse read, which carries their frame formats. The read
  // is tried twice; when it still fails it answers no scenes: nothing that cannot be classified
  // is listed (fail closed: a list never offers a scene whose video JSON would answer 404), and
  // a failed read never fails the page.
  const browseScenes = async (ids) => {
    if (ids.length === 0) return [];
    return (
      (await quietly(() => catalog.listScenesByIds(ids))) ||
      (await quietly(() => catalog.listScenesByIds(ids))) ||
      []
    );
  };

  // An owner list's scenes as DeoVR entries. Owner lists embed short summaries without frame
  // formats, so the scenes are read again through browseScenes, and a scene DeoVR cannot show
  // (cubemap only, right-eye-first fisheye) is left out.
  const ownerEntries = async (items) => {
    const embedded = items.map((entry) => entry?.scene).filter((scene) => scene?.id);
    if (embedded.length === 0) return [];
    const browsed = await browseScenes(embedded.map((scene) => scene.id));
    const byId = new Map(browsed.map((scene) => [scene.id, scene]));
    return entries(
      embedded.filter((scene) => byId.has(scene.id)).map((scene) => byId.get(scene.id))
    );
  };

  // Page `page` of an owner list (favorites, continue), walking its cursors from the start: owner
  // lists are short and are never shared, so their cursors are not kept. A page past the end,
  // or past OWNER_MAX_PAGE, is empty: never a repeat of another page.
  const ownerRail = async (rail, name, page = 1) => {
    const libraryId = await catalog.getLibraryId();
    const number = Math.max(1, Number(page) || 1);
    const named = number > 1 ? `${name} (page ${number})` : name;
    if (number > OWNER_MAX_PAGE) return { name: named, list: [] };
    let cursor = '';
    for (let at = 1; ; at += 1) {
      const parameters = new URLSearchParams({ limit: String(pageSize) });
      if (cursor) parameters.set('cursor', cursor);
      const result = await ownerJson(
        `/api/v1/libraries/${encodeURIComponent(libraryId)}/${rail}?${parameters}`
      );
      if (!result) return at === 1 ? null : { name: named, list: [] };
      if (at === number) return { name: named, list: await ownerEntries(result.items || []) };
      cursor = result.nextCursor || '';
      if (!cursor) return { name: named, list: [] };
    }
  };

  // The owner's newest history entries, at most DEOVR_HISTORY_LIMIT.
  const newestHistory = (history) => (history?.items || []).slice(0, DEOVR_HISTORY_LIMIT);

  const historyGroups = (history, byId) => {
    const entries = newestHistory(history).filter((entry) => byId.has(entry.sceneId));
    const mostPlayed = entries
      .slice()
      .sort((left, right) => Number(right.playCount || 0) - Number(left.playCount || 0));
    return [
      {
        name: 'Recently Watched',
        list: entries
          .map((entry) => byId.get(entry.sceneId))
          .filter(deovrListable)
          .map(lazy),
      },
      {
        name: 'Most Played',
        list: mostPlayed
          .map((entry) => byId.get(entry.sceneId))
          .filter(deovrListable)
          .map(lazy),
      },
    ];
  };

  // The most-used studios and performers, and the featured categories or failing those
  // the most-used tags: one group each, holding their newest scenes.
  const entityGroupsOf = async () => {
    const [studios, performers, featured] = await Promise.all([
      quietly(() =>
        catalog.listEntityDirectory('studio', { video: chosenVideo, limit: entityGroups })
      ),
      quietly(() =>
        catalog.listEntityDirectory('performer', { video: chosenVideo, limit: entityGroups })
      ),
      quietly(() => catalog.listFeaturedCategories()),
    ]);
    let categories = (featured || []).map((category) => ({
      label: 'Category',
      name: category.name,
      query: { featuredCategory: category.tagId },
    }));
    if (categories.length === 0) {
      categories = (
        (await quietly(() =>
          catalog.listEntityDirectory('tag', { video: chosenVideo, limit: entityGroups })
        )) || []
      )
        .filter((tag) => Number(tag.sceneCount || 0) > 0)
        .map((tag) => ({ label: 'Category', name: tag.name, query: { tagId: tag.id } }));
    }
    const top = (entities, kind) =>
      (entities || [])
        .filter((entity) => Number(entity.sceneCount || 0) > 0)
        .slice(0, entityGroups)
        .map((entity) => ({
          label: ENTITY_LABELS[kind],
          name: entity.name,
          query: { [ENTITY_FILTERS[kind]]: entity.id },
        }));
    return [
      ...top(studios, 'studio'),
      ...top(performers, 'performer'),
      ...categories.slice(0, entityGroups),
    ];
  };

  const playlistGroupsOf = async (playlists) => {
    const chosen = (playlists?.items || []).slice(0, playlistGroups);
    const details = await mapLimited(chosen, CORE_READ_CONCURRENCY, (playlist) =>
      ownerJson(`/api/v1/playlists/${encodeURIComponent(playlist.id)}`)
    );
    const ids = details.map((detail) =>
      (detail?.items || [])
        .map((entry) => entry.sceneId)
        .filter(Boolean)
        .slice(0, groupSize)
    );
    const scenes = await browseScenes(ids.flat());
    const byId = new Map(scenes.map((scene) => [scene.id, scene]));
    return chosen.map((playlist, index) => ({
      name: `Playlist: ${playlist.name}`,
      list: entries(ids[index].filter((id) => byId.has(id)).map((id) => byId.get(id))),
    }));
  };

  return {
    async home() {
      const sceneKeys = chosenVideo ? ['recent', 'latest'] : ['recent', 'latest', 'flat'];
      const [sceneGroups, entityGroupList, favorites, ownerData] = await Promise.all([
        Promise.all(sceneKeys.map((key) => sceneList(key))),
        (async () => {
          const groups = await entityGroupsOf();
          return mapLimited(groups, CORE_READ_CONCURRENCY, async (group) => ({
            name: `${group.label}: ${group.name}`,
            list: (
              (
                await quietly(() =>
                  catalog.listScenePage({
                    ...group.query,
                    ...(chosenVideo ? { video: chosenVideo } : {}),
                    limit: groupSize,
                  })
                )
              )?.items || []
            )
              .filter(deovrListable)
              .map(lazy),
          }));
        })(),
        owner ? ownerRail('favorites', 'Favorites') : null,
        (async () => {
          if (!owner) return null;
          const on = await personalizationOn();
          const [continuing, history, playlists] = await Promise.all([
            on ? ownerRail('continue', 'Continue Watching') : null,
            on ? ownerJson('/api/v1/history') : null,
            ownerJson('/api/v1/playlists'),
          ]);
          const historyIds = newestHistory(history)
            .map((entry) => entry.sceneId)
            .filter(Boolean);
          const [historyScenes, playlistGroupList] = await Promise.all([
            browseScenes(historyIds),
            playlists ? playlistGroupsOf(playlists) : [],
          ]);
          return {
            continuing,
            history,
            byId: new Map(historyScenes.map((scene) => [scene.id, scene])),
            playlists: playlistGroupList,
          };
        })(),
      ]);
      const groups = [...sceneGroups];
      if (favorites) groups.push(favorites);
      if (ownerData?.continuing) groups.push(ownerData.continuing);
      if (ownerData?.history) groups.push(...historyGroups(ownerData.history, ownerData.byId));
      groups.push(...entityGroupList);
      if (ownerData?.playlists) groups.push(...ownerData.playlists);
      return groups.filter((group, index) => index === 0 || group.list.length > 0);
    },

    // A numbered page of a scene list or of the owner's favorites, continue or history, or null
    // for an unknown list. The history lists are one page: Core keeps the newest 100 entries.
    async listPage(key, page = 1) {
      if (SCENE_LISTS[key]) return sceneList(key, page);
      if (!owner) return null;
      if (key === 'favorites') return ownerRail('favorites', 'Favorites', page);
      if (!['continue', 'history', 'mostplayed'].includes(key) || !(await personalizationOn())) {
        return null;
      }
      if (key === 'continue') return ownerRail('continue', 'Continue Watching', page);
      if (page > 1)
        return { name: key === 'history' ? 'Recently Watched' : 'Most Played', list: [] };
      const history = await ownerJson('/api/v1/history');
      if (!history) return null;
      const ids = newestHistory(history)
        .map((entry) => entry.sceneId)
        .filter(Boolean);
      const scenes = await browseScenes(ids);
      const [recent, mostPlayed] = historyGroups(
        history,
        new Map(scenes.map((scene) => [scene.id, scene]))
      );
      return key === 'history' ? recent : mostPlayed;
    },

    // Every scene of a studio, performer or tag, newest first, a numbered page at a time.
    async entityScenes(kind, entityId, name, page = 1) {
      const filter = ENTITY_FILTERS[kind];
      if (!filter) return null;
      const items = await scenePage(
        `${kind}:${entityId}|${chosenVideo}`,
        { [filter]: entityId, ...(chosenVideo ? { video: chosenVideo } : {}) },
        page
      );
      return { name: page > 1 ? `${name} (page ${page})` : name, list: entries(items) };
    },

    // A numbered page of one of the owner's playlists, in its order. Entries outside the
    // account scope are skipped.
    async playlist(playlistId, name, page = 1) {
      const playlist = await ownerJson(`/api/v1/playlists/${encodeURIComponent(playlistId)}`);
      if (!playlist) return null;
      const sceneIds = (playlist.items || []).map((entry) => entry.sceneId).filter(Boolean);
      const start = (Math.max(1, page) - 1) * pageSize;
      const scenes = await browseScenes(sceneIds.slice(start, start + pageSize));
      return { name: name || playlist.name, list: entries(scenes) };
    },
  };
}
