import { infiniteQueryOptions } from '@tanstack/react-query';
import type { PerformerBrowseFilter } from '../../modules/browse/performerBrowseRouteState';
import { listEntityViews, type EntityViewSort } from '../velvet/catalogViewModels';
import { queryKeys } from './keys';

interface PerformerBrowseInfiniteQueryInput {
  libraryId: string;
  perPage: number;
  sortBy: string;
  direction: string;
  performerFilter?: PerformerBrowseFilter;
}

// Route sorts the performer directory can honour; anything else falls back to newest first.
const toEntityViewSort = (sortBy: string): EntityViewSort => {
  if (sortBy === 'name') return 'name';
  if (sortBy === 'scene_count' || sortBy === 'scenes_count') return 'scene_count';
  return 'created_at';
};

export const performerBrowseInfiniteQueryOptions = ({
  libraryId,
  perPage,
  sortBy,
  direction,
  performerFilter,
}: PerformerBrowseInfiniteQueryInput) =>
  infiniteQueryOptions({
    queryKey: queryKeys.performers({
      libraryId,
      perPage,
      sortBy,
      direction,
      performerFilter,
      source: 'velvet',
    }),
    initialPageParam: null as string | null,
    queryFn: async ({ pageParam, signal }) => {
      const query = performerFilter?.name?.value;
      const page = await listEntityViews(
        'performer',
        pageParam,
        signal,
        perPage,
        typeof query === 'string' ? query : undefined,
        toEntityViewSort(sortBy),
        { libraryId, direction: direction.toUpperCase() === 'ASC' ? 'asc' : 'desc' }
      );
      return {
        findPerformers: {
          count: page.total,
          performers: page.entities,
        },
        nextCursor: page.nextCursor,
      };
    },
    getNextPageParam: (lastPage) => lastPage.nextCursor ?? undefined,
    enabled: Boolean(libraryId),
  });
