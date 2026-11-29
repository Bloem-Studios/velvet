import { infiniteQueryOptions } from '@tanstack/react-query';
import type { StudioBrowseFilter } from '../../modules/browse/studioBrowseRouteState';
import { listEntityViews } from '../velvet/catalogViewModels';
import { queryKeys } from './keys';

interface StudioBrowseInfiniteQueryInput {
  perPage: number;
  sortBy: string;
  direction: string;
  studioFilter?: StudioBrowseFilter;
}

export const studioBrowseInfiniteQueryOptions = ({
  perPage,
  sortBy,
  direction,
  studioFilter,
}: StudioBrowseInfiniteQueryInput) =>
  infiniteQueryOptions({
    queryKey: queryKeys.studios({ perPage, sortBy, direction, studioFilter, source: 'velvet' }),
    initialPageParam: null as string | null,
    queryFn: async ({ pageParam, signal }) => {
      const query = studioFilter?.name?.value;
      const page = await listEntityViews(
        'studio',
        pageParam,
        signal,
        perPage,
        typeof query === 'string' ? query : undefined
      );
      return {
        findStudios: { count: page.entities.length, studios: page.entities },
        nextCursor: page.nextCursor,
      };
    },
    getNextPageParam: (lastPage) => lastPage.nextCursor ?? undefined,
  });
