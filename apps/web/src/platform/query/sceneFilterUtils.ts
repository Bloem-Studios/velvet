import type { WatchedSceneVisibility } from '../../types/filters';
import type { QueryKeyValue } from './keys';

export type SceneFilterObject = Record<string, QueryKeyValue>;

export interface WatchedHistorySceneFilterInput {
  sceneFilter?: SceneFilterObject | null;
  watchedSceneIds?: Array<string | number | null | undefined>;
  watchedSceneVisibility?: WatchedSceneVisibility;
}

const MAX_WATCHED_SCENE_EXCLUSIONS = 250;

const normalizeWatchedSceneIds = (
  watchedSceneIds: Array<string | number | null | undefined> = []
): number[] => {
  const seen = new Set<number>();

  for (const id of watchedSceneIds) {
    const numericId = typeof id === 'number' ? id : Number.parseInt(String(id ?? ''), 10);

    if (!Number.isInteger(numericId) || numericId <= 0 || seen.has(numericId)) {
      continue;
    }

    seen.add(numericId);

    if (seen.size >= MAX_WATCHED_SCENE_EXCLUSIONS) {
      break;
    }
  }

  return Array.from(seen);
};

const buildIdExclusionChain = (ids: number[]): SceneFilterObject | undefined => {
  let filter: SceneFilterObject | undefined;

  for (let index = ids.length - 1; index >= 0; index -= 1) {
    filter = {
      id: {
        value: ids[index],
        modifier: 'NOT_EQUALS',
      },
      ...(filter ? { AND: filter } : {}),
    };
  }

  return filter;
};

export const mergeSceneFilterWithWatchedHistoryExclusion = ({
  sceneFilter,
  watchedSceneIds,
  watchedSceneVisibility = 'show',
}: WatchedHistorySceneFilterInput): SceneFilterObject | undefined => {
  const baseFilter = sceneFilter ? { ...sceneFilter } : undefined;

  if (watchedSceneVisibility === 'show') {
    return baseFilter;
  }

  const watchedFilter = buildIdExclusionChain(normalizeWatchedSceneIds(watchedSceneIds));
  if (!watchedFilter) {
    return baseFilter;
  }

  if (!baseFilter) {
    return watchedFilter;
  }

  return {
    ...baseFilter,
    AND: baseFilter.AND
      ? {
          ...watchedFilter,
          AND: baseFilter.AND,
        }
      : watchedFilter,
  };
};
