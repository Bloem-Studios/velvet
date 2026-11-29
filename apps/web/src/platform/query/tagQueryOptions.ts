import { infiniteQueryOptions } from '@tanstack/react-query';
import type { TagBrowseFilter } from '../../modules/browse/tagBrowseRouteState';
import { listEntityViews } from '../velvet/catalogViewModels';
import { queryKeys } from './keys';

interface TagBrowseInfiniteQueryInput {
  perPage: number;
  sortBy: string;
  direction: string;
  tagFilter?: TagBrowseFilter;
}

export const tagBrowseInfiniteQueryOptions = ({
  perPage,
  sortBy,
  direction,
  tagFilter,
}: TagBrowseInfiniteQueryInput) =>
  infiniteQueryOptions({
    queryKey: queryKeys.tags({ perPage, sortBy, direction, tagFilter, source: 'velvet' }),
    initialPageParam: null as string | null,
    queryFn: async ({ pageParam, signal }) => {
      const query = tagFilter?.name?.value;
      const page = await listEntityViews(
        'tag',
        pageParam,
        signal,
        perPage,
        typeof query === 'string' ? query : undefined
      );
      return {
        findTags: { count: page.entities.length, tags: page.entities },
        nextCursor: page.nextCursor,
      };
    },
    getNextPageParam: (lastPage) => lastPage.nextCursor ?? undefined,
  });
