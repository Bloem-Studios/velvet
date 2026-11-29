import { getFavoriteSceneIds, getFavoriteScenes } from '../../../server/personalization-data.js';
import { PROTOCOL_SCENE_FIELDS } from './protocol-browse-query.js';

export { PROTOCOL_SCENE_FIELDS } from './protocol-browse-query.js';

const fuzzyScore = (needle, haystack) => {
  if (!needle || !haystack) return 0;
  const query = String(needle).toLowerCase().trim();
  const value = String(haystack).toLowerCase().trim();
  if (value === query) return 10;
  if (value.startsWith(query)) return 8;
  if (value.includes(query)) return 7;
  let queryIndex = 0;
  for (let index = 0; index < value.length && queryIndex < query.length; index += 1) {
    if (value[index] === query[queryIndex]) queryIndex += 1;
  }
  return queryIndex === query.length ? Math.max(0.1, query.length / value.length) : 0;
};

export const PROTOCOL_ENTITY_PAGE_SIZE = 50;

const emptyFavorites = {
  scenes: [],
  performers: [],
  studios: [],
  tags: [],
};

const toIntegerId = (value) => parseInt(String(value), 10);

const getQueryValue = (query, pascalName, camelName, fallback = undefined) =>
  query?.[pascalName] ?? query?.[camelName] ?? fallback;

const parseLimit = (value, fallback, max) => Math.min(parseInt(value, 10) || fallback, max);

export function scoreProtocolScene(query, scene) {
  if (!query) return 1;

  const titleScore = fuzzyScore(query, scene.title || '');
  const detailsScore = fuzzyScore(query, scene.details || '') * 0.3;
  const studioScore = fuzzyScore(query, scene.studio?.name || '') * 0.6;
  const performerScore = (scene.performers || []).reduce(
    (maxScore, performer) => Math.max(maxScore, fuzzyScore(query, performer.name || '')),
    0
  );
  const tagScore = (scene.tags || []).reduce(
    (maxScore, tag) => Math.max(maxScore, fuzzyScore(query, tag.name || '')),
    0
  );

  return performerScore * 1.5 + titleScore + studioScore + tagScore * 0.5 + detailsScore;
}

export function normalizeProtocolItemsQuery(query = {}) {
  const parentId = getQueryValue(query, 'ParentId', 'parentId');
  const startIndex = parseInt(getQueryValue(query, 'StartIndex', 'startIndex', '0'), 10) || 0;
  const limit = parseLimit(getQueryValue(query, 'Limit', 'limit', '50'), 100, 100);
  const sortBy = getQueryValue(query, 'SortBy', 'sortBy', 'DateCreated');
  const sortOrder = getQueryValue(query, 'SortOrder', 'sortOrder', 'Descending');
  const includeItemTypes = getQueryValue(query, 'IncludeItemTypes', 'includeItemTypes');
  const filters = getQueryValue(query, 'Filters', 'filters');
  const filtersList = filters
    ? String(filters)
        .split(',')
        .map((filter) => filter.trim().toLowerCase())
    : [];

  return {
    parentId,
    startIndex,
    limit,
    sortBy: String(sortBy || ''),
    sortOrder: String(sortOrder || ''),
    includeItemTypes: includeItemTypes
      ? String(includeItemTypes)
          .split(',')
          .map((type) => type.trim())
      : [],
    searchTerm: String(getQueryValue(query, 'SearchTerm', 'searchTerm', '') || ''),
    personIds: String(getQueryValue(query, 'PersonIds', 'personIds', '') || ''),
    studioIds: String(getQueryValue(query, 'StudioIds', 'studioIds', '') || ''),
    genreIds: String(getQueryValue(query, 'GenreIds', 'genreIds', '') || ''),
    genres: String(getQueryValue(query, 'Genres', 'genres', '') || ''),
    tags: String(getQueryValue(query, 'Tags', 'tags', '') || ''),
    hasFavoriteFilter:
      query.IsFavorite === 'true' ||
      query.IsFavorite === true ||
      query.isFavorite === 'true' ||
      query.isFavorite === true ||
      filtersList.includes('isfavorite'),
  };
}

export function buildProtocolSceneFilter(input) {
  const sceneFilter = {};

  if (input.parentId?.startsWith('studio-')) {
    sceneFilter.studios = {
      modifier: 'INCLUDES',
      value: [toIntegerId(input.parentId.replace('studio-', ''))],
    };
  } else if (input.parentId?.startsWith('tag-')) {
    sceneFilter.tags = {
      modifier: 'INCLUDES',
      value: [toIntegerId(input.parentId.replace('tag-', ''))],
    };
  }

  if (input.personIds) {
    sceneFilter.performers = {
      modifier: 'INCLUDES',
      value: input.personIds.split(',').map((id) => toIntegerId(id.replace('performer-', ''))),
    };
  }

  if (input.studioIds) {
    sceneFilter.studios = {
      modifier: 'INCLUDES',
      value: input.studioIds.split(',').map((id) => toIntegerId(id.replace('studio-', ''))),
    };
  }

  if (input.genreIds || input.genres || input.tags) {
    const genreIdList = input.genreIds
      ? input.genreIds.split(',').map((id) => id.replace('tag-', ''))
      : [];
    const genreList = input.genres ? input.genres.split(',') : [];
    const tagList = input.tags ? input.tags.split(',') : [];

    if (genreIdList.length > 0) {
      sceneFilter.tags = {
        modifier: 'INCLUDES',
        value: genreIdList.map(toIntegerId),
      };
    } else if (genreList.length > 0 || tagList.length > 0) {
      sceneFilter.tags = {
        modifier: 'INCLUDES',
        value: [...genreList, ...tagList],
      };
    }
  }

  return Object.keys(sceneFilter).length > 0 ? sceneFilter : undefined;
}

export function mapProtocolSort(input) {
  if (input.parentId === 'recently-released') {
    return { sort: 'date', direction: 'DESC' };
  }

  const primarySort = input.sortBy.split(',')[0];
  const sortMap = {
    DateCreated: 'created_at',
    DateLastContentAdded: 'created_at',
    PremiereDate: 'date',
    Date: 'date',
    SortName: 'title',
    Name: 'title',
    Random: 'random',
    PlayCount: 'play_count',
    DatePlayed: 'last_played_at',
    ProductionYear: 'date',
    CommunityRating: 'rating',
    CriticRating: 'rating',
    Runtime: 'duration',
    DateAdded: 'created_at',
  };

  return {
    sort: sortMap[primarySort] || 'created_at',
    direction: input.sortOrder === 'Ascending' ? 'ASC' : 'DESC',
  };
}

export function createProtocolBrowseCatalog({ graphqlFetch, userDataStore, playbackStore } = {}) {
  if (typeof graphqlFetch !== 'function') {
    throw new Error('Protocol Browse Catalog requires a graphqlFetch adapter');
  }

  const getStoredFavorites = async (userId) => {
    if (!userId || !userDataStore?.getUserData) return emptyFavorites;
    try {
      return (await userDataStore.getUserData(userId, 'favorites')) || emptyFavorites;
    } catch {
      return emptyFavorites;
    }
  };

  const getUserFavoriteIds = async (userId) =>
    getFavoriteSceneIds(await getStoredFavorites(userId));
  const getUserFavoriteRecords = async (userId) =>
    getFavoriteScenes(await getStoredFavorites(userId));

  const findScenes = async ({ filter = {}, sceneFilter } = {}) => {
    const data = await graphqlFetch(
      `
        query FindProtocolScenes($filter: FindFilterType, $scene_filter: SceneFilterType) {
          findScenes(filter: $filter, scene_filter: $scene_filter) {
            count
            scenes { ${PROTOCOL_SCENE_FIELDS} }
          }
        }
      `,
      {
        filter,
        scene_filter: sceneFilter,
      }
    );

    return {
      count: data.findScenes?.count || 0,
      scenes: data.findScenes?.scenes || [],
    };
  };

  const getSceneById = async (sceneId) => {
    const result = await findScenes({
      filter: { per_page: 1 },
      sceneFilter: { id: { value: toIntegerId(sceneId), modifier: 'EQUALS' } },
    });
    return result.scenes[0] || null;
  };

  const getRecentlyAddedScenes = async (limit = PROTOCOL_ENTITY_PAGE_SIZE) =>
    (
      await findScenes({
        filter: { sort: 'created_at', direction: 'DESC', per_page: limit },
      })
    ).scenes;

  const getLatestReleaseScenes = async (limit = PROTOCOL_ENTITY_PAGE_SIZE) =>
    (
      await findScenes({
        filter: { sort: 'date', direction: 'DESC', per_page: limit },
      })
    ).scenes;

  const getScenesByTag = async (tagId, limit = PROTOCOL_ENTITY_PAGE_SIZE) =>
    (
      await findScenes({
        filter: { sort: 'date', direction: 'DESC', per_page: limit },
        sceneFilter: { tags: { value: [tagId], modifier: 'INCLUDES' } },
      })
    ).scenes;

  const getScenesByStudio = async (studioId, limit = PROTOCOL_ENTITY_PAGE_SIZE) =>
    (
      await findScenes({
        filter: { sort: 'date', direction: 'DESC', per_page: limit },
        sceneFilter: { studios: { value: [studioId], modifier: 'INCLUDES' } },
      })
    ).scenes;

  const getVRTags = async () => {
    const query = `
      query FindVRTags($tag_filter: TagFilterType) {
        findTags(tag_filter: $tag_filter, filter: { per_page: 100 }) {
          tags { id name sceneCount }
        }
      }
    `;
    const vrPatterns = ['180', '360', 'vr', 'virtual'];
    const allTags = [];

    for (const pattern of vrPatterns) {
      try {
        const data = await graphqlFetch(query, {
          tag_filter: { name: { value: pattern, modifier: 'INCLUDES' } },
        });
        allTags.push(...(data.findTags?.tags || []));
      } catch {
        // Individual tag searches are best-effort.
      }
    }

    const seen = new Set();
    return allTags.filter((tag) => {
      if (seen.has(tag.id)) return false;
      seen.add(tag.id);
      return tag.sceneCount > 0;
    });
  };

  const getVRStudios = async () => {
    const data = await graphqlFetch(
      `
        query FindStudios($filter: FindFilterType) {
          findStudios(filter: $filter) {
            studios { id name sceneCount }
          }
        }
      `,
      { filter: { sort: 'scenes_count', direction: 'DESC', per_page: 20 } }
    );
    return (data.findStudios?.studios || []).filter((studio) => studio.sceneCount > 0);
  };

  const getStudiosLibraryPage = async ({
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) => {
    const perPage = parseLimit(limit, PROTOCOL_ENTITY_PAGE_SIZE, 100);
    const data = await graphqlFetch(
      `
        query FindStudios($filter: FindFilterType) {
          findStudios(filter: $filter) {
            count
            studios { id name image_path sceneCount }
          }
        }
      `,
      {
        filter: {
          page: Math.floor(startIndex / perPage) + 1,
          per_page: perPage,
          sort: 'name',
          direction: 'ASC',
        },
      }
    );

    return {
      studios: data.findStudios?.studios || [],
      total: data.findStudios?.count || 0,
      startIndex,
    };
  };

  const getPerformersLibraryPage = async ({
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) => {
    const perPage = parseLimit(limit, PROTOCOL_ENTITY_PAGE_SIZE, 100);
    const data = await graphqlFetch(
      `
        query FindPerformers($filter: FindFilterType) {
          findPerformers(filter: $filter) {
            count
            performers { id name image_path sceneCount }
          }
        }
      `,
      {
        filter: {
          page: Math.floor(startIndex / perPage) + 1,
          per_page: perPage,
          sort: 'name',
          direction: 'ASC',
        },
      }
    );

    return {
      performers: data.findPerformers?.performers || [],
      total: data.findPerformers?.count || 0,
      startIndex,
    };
  };

  const getTagsLibraryPage = async ({ startIndex = 0, limit = PROTOCOL_ENTITY_PAGE_SIZE } = {}) => {
    const perPage = parseLimit(limit, PROTOCOL_ENTITY_PAGE_SIZE, 100);
    const data = await graphqlFetch(
      `
        query FindTags($filter: FindFilterType) {
          findTags(filter: $filter) {
            count
            tags { id name image_path sceneCount }
          }
        }
      `,
      {
        filter: {
          page: Math.floor(startIndex / perPage) + 1,
          per_page: perPage,
          sort: 'name',
          direction: 'ASC',
        },
      }
    );

    return {
      tags: data.findTags?.tags || [],
      total: data.findTags?.count || 0,
      startIndex,
    };
  };

  const getFavoriteScenesPage = async ({
    userId,
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) => {
    const perPage = parseLimit(limit, PROTOCOL_ENTITY_PAGE_SIZE, 100);
    const favorites = await getUserFavoriteRecords(userId);

    return {
      favorites: favorites.slice(startIndex, startIndex + perPage),
      total: favorites.length,
      startIndex,
    };
  };

  const getSceneLibraryPage = async ({
    userId,
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
    sort = 'date',
    direction = 'DESC',
    sceneFilter,
  } = {}) => {
    const perPage = parseLimit(limit, PROTOCOL_ENTITY_PAGE_SIZE, 100);
    const result = await findScenes({
      filter: {
        page: Math.floor(startIndex / perPage) + 1,
        per_page: perPage,
        sort,
        direction,
      },
      sceneFilter,
    });
    const progressMap = playbackStore?.getAllPlaybackProgress?.(userId) || new Map();
    const favoriteIds = await getUserFavoriteIds(userId);

    return {
      scenes: result.scenes.map((scene) => ({
        scene,
        playbackProgress: progressMap.get(scene.id),
        isFavorite: favoriteIds.has(scene.id),
      })),
      total: result.count,
      startIndex,
    };
  };

  const getStudioScenePage = async ({
    studioId,
    userId,
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) =>
    getSceneLibraryPage({
      userId,
      startIndex,
      limit,
      sceneFilter: {
        studios: { value: [String(studioId)], modifier: 'INCLUDES' },
      },
    });

  const getTagScenePage = async ({
    tagId,
    userId,
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) =>
    getSceneLibraryPage({
      userId,
      startIndex,
      limit,
      sceneFilter: {
        tags: { value: [String(tagId)], modifier: 'INCLUDES' },
      },
    });

  const getPerformerScenePage = async ({
    performerId,
    userId,
    startIndex = 0,
    limit = PROTOCOL_ENTITY_PAGE_SIZE,
  } = {}) =>
    getSceneLibraryPage({
      userId,
      startIndex,
      limit,
      sceneFilter: {
        performers: { value: [String(performerId)], modifier: 'INCLUDES' },
      },
    });

  const findMatchingTagIds = async (searchTerm) => {
    const query = String(searchTerm || '').trim();
    if (query.length < 2) return [];

    const data = await graphqlFetch(
      `
        query FindMatchingWebXRTags($filter: FindFilterType) {
          findTags(filter: $filter) {
            tags { id name }
          }
        }
      `,
      { filter: { q: query, per_page: 25 } }
    );
    const normalizedQuery = query.toLocaleLowerCase();
    return (data.findTags?.tags || [])
      .filter((tag) =>
        String(tag.name || '')
          .trim()
          .toLocaleLowerCase()
          .includes(normalizedQuery)
      )
      .map((tag) => String(tag.id))
      .filter(Boolean);
  };

  const getProtocolLibraryItems = async ({ query = {}, userId }) => {
    const input = normalizeProtocolItemsQuery(query);

    if (input.parentId === 'studios-library') {
      return {
        kind: 'studios',
        ...(await getStudiosLibraryPage({ startIndex: input.startIndex, limit: input.limit })),
      };
    }

    if (input.parentId === 'tags-library') {
      return {
        kind: 'tags',
        ...(await getTagsLibraryPage({ startIndex: input.startIndex, limit: input.limit })),
      };
    }

    if (input.hasFavoriteFilter) {
      const wantsScenes =
        input.includeItemTypes.length === 0 ||
        input.includeItemTypes.includes('Movie') ||
        input.includeItemTypes.includes('Video');
      if (!wantsScenes) {
        return { kind: 'favorites', favorites: [], total: 0, startIndex: input.startIndex };
      }

      return {
        kind: 'favorites',
        ...(await getFavoriteScenesPage({
          userId,
          startIndex: input.startIndex,
          limit: input.limit,
        })),
      };
    }

    const sort = mapProtocolSort(input);
    const sceneFilter = buildProtocolSceneFilter(input);
    const isSearching = input.searchTerm.length >= 2;
    const fetchLimit = isSearching ? Math.min(input.limit * 5, 200) : input.limit;

    const result = await findScenes({
      filter: {
        page: isSearching ? 1 : Math.floor(input.startIndex / input.limit) + 1,
        per_page: fetchLimit,
        sort: isSearching ? undefined : sort.sort,
        direction: isSearching ? undefined : sort.direction,
        q: isSearching ? input.searchTerm : undefined,
      },
      sceneFilter,
    });

    let scenes = result.scenes;
    let total = result.count;
    if (isSearching) {
      const scoredScenes = scenes
        .map((scene) => ({ scene, score: scoreProtocolScene(input.searchTerm, scene) }))
        .filter((item) => item.score > 0)
        .sort((a, b) => b.score - a.score);
      total = scoredScenes.length;
      scenes = scoredScenes
        .slice(input.startIndex, input.startIndex + input.limit)
        .map((item) => item.scene);
    }

    const progressMap = playbackStore?.getAllPlaybackProgress?.(userId) || new Map();
    const favoriteIds = await getUserFavoriteIds(userId);

    return {
      kind: 'scenes',
      scenes: scenes.map((scene) => ({
        scene,
        playbackProgress: progressMap.get(scene.id),
        isFavorite: favoriteIds.has(scene.id),
      })),
      total,
      startIndex: input.startIndex,
    };
  };

  const getProtocolLatestScenes = async ({ userId, limit = 20 } = {}) => {
    const scenes = await getRecentlyAddedScenes(parseLimit(limit, 20, 50));
    const progressMap = playbackStore?.getAllPlaybackProgress?.(userId) || new Map();
    const favoriteIds = await getUserFavoriteIds(userId);
    return scenes.map((scene) => ({
      scene,
      playbackProgress: progressMap.get(scene.id),
      isFavorite: favoriteIds.has(scene.id),
    }));
  };

  const getProtocolSuggestions = async ({ userId, limit = 20 } = {}) => {
    const result = await findScenes({
      filter: { per_page: parseLimit(limit, 20, 50), sort: 'random', direction: 'DESC' },
    });
    const progressMap = playbackStore?.getAllPlaybackProgress?.(userId) || new Map();
    const favoriteIds = await getUserFavoriteIds(userId);
    return result.scenes.map((scene) => ({
      scene,
      playbackProgress: progressMap.get(scene.id),
      isFavorite: favoriteIds.has(scene.id),
    }));
  };

  const getProtocolSearchHints = async ({ searchTerm, limit = 20 } = {}) => {
    const query = String(searchTerm || '').trim();
    if (query.length < 2) {
      return { scenes: [], total: 0 };
    }

    const result = await findScenes({
      filter: { q: query, per_page: Math.min(parseLimit(limit, 20, 50) * 5, 200) },
    });
    const scoredScenes = result.scenes
      .map((scene) => ({ scene, score: scoreProtocolScene(query, scene) }))
      .filter((item) => item.score > 0)
      .sort((a, b) => b.score - a.score)
      .slice(0, parseLimit(limit, 20, 50));

    return {
      scenes: scoredScenes.map(({ scene }) => scene),
      total: scoredScenes.length,
    };
  };

  return {
    findScenes,
    getSceneById,
    getRecentlyAddedScenes,
    getLatestReleaseScenes,
    getScenesByTag,
    getScenesByStudio,
    getUserFavoriteIds,
    getUserFavoriteRecords,
    getVRTags,
    getVRStudios,
    getPerformersLibraryPage,
    getStudiosLibraryPage,
    getTagsLibraryPage,
    getFavoriteScenesPage,
    getSceneLibraryPage,
    getStudioScenePage,
    getTagScenePage,
    getPerformerScenePage,
    findMatchingTagIds,
    getProtocolLibraryItems,
    getProtocolLatestScenes,
    getProtocolSuggestions,
    getProtocolSearchHints,
  };
}
