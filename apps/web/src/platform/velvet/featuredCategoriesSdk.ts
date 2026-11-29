import { queryOptions } from '@tanstack/react-query';

import {
  getFeaturedCategoryCuration as sdkGetFeaturedCategoryCuration,
  getFeaturedCategoryStatus as sdkGetFeaturedCategoryStatus,
  listFeaturedCategories as sdkListFeaturedCategories,
  setFeaturedCategoryCuration as sdkSetFeaturedCategoryCuration,
  type ContentCategory,
  type FeaturedCategory,
  type FeaturedCategoryCuration,
  type FeaturedCategoryList,
  type FeaturedCategoryStatus,
} from './generated';
import { callVelvetSdk, compatibleVelvetSignal } from './sdkTransport';
import { queryKeys } from '../query/keys';

export type {
  FeaturedCategory,
  FeaturedCategoryCuration,
  FeaturedCategoryList,
  FeaturedCategoryStatus,
};

/**
 * The Categories page's featured tiles. Core applies the content type and the
 * administrator's curation; it reads no viewing history, so personalization never reorders them.
 */
export const listFeaturedCategories = (
  libraryId: string,
  category: ContentCategory | undefined,
  signal?: AbortSignal
): Promise<FeaturedCategoryList> =>
  callVelvetSdk(() =>
    sdkListFeaturedCategories({
      path: { libraryId },
      query: category ? { category } : undefined,
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

/** Administrator only. */
export const getFeaturedCategoryCuration = (
  libraryId: string,
  signal?: AbortSignal
): Promise<FeaturedCategoryCuration> =>
  callVelvetSdk(() =>
    sdkGetFeaturedCategoryCuration({
      path: { libraryId },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

/** Administrator only; replaces the library's curation. */
export const setFeaturedCategoryCuration = (
  libraryId: string,
  curation: FeaturedCategoryCuration
): Promise<FeaturedCategoryCuration> =>
  callVelvetSdk(() =>
    sdkSetFeaturedCategoryCuration({ path: { libraryId }, body: curation, throwOnError: true })
  );

/** Administrator only: when the calculation ran, whether one runs now, the last outcome. */
export const getFeaturedCategoryStatus = (
  libraryId: string,
  signal?: AbortSignal
): Promise<FeaturedCategoryStatus> =>
  callVelvetSdk(() =>
    sdkGetFeaturedCategoryStatus({
      path: { libraryId },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

/** How often, and how many times, the grid looks again before the first calculation lands. */
export const FEATURED_PREPARING_POLL_MS = 5_000;
export const FEATURED_PREPARING_POLLS = 24;

export const featuredCategoriesQuery = (libraryId: string, category: ContentCategory | undefined) =>
  queryOptions({
    queryKey: queryKeys.featuredCategories(libraryId, category),
    queryFn: ({ signal }) => listFeaturedCategories(libraryId, category, signal),
    enabled: Boolean(libraryId),
    staleTime: 60_000,
    // Before the first calculation the list is empty; look again for a bounded while.
    refetchInterval: (query) =>
      query.state.data &&
      query.state.data.computedAt === null &&
      query.state.dataUpdateCount < FEATURED_PREPARING_POLLS
        ? FEATURED_PREPARING_POLL_MS
        : false,
  });

export const featuredCategoryStatusQuery = (libraryId: string) =>
  queryOptions({
    queryKey: queryKeys.featuredCategoryStatus(libraryId),
    queryFn: ({ signal }) => getFeaturedCategoryStatus(libraryId, signal),
    enabled: Boolean(libraryId),
    refetchInterval: (query) => (query.state.data?.running ? 3_000 : false),
  });

export const featuredCategoryCurationQuery = (libraryId: string) =>
  queryOptions({
    queryKey: queryKeys.featuredCategoryCuration(libraryId),
    queryFn: ({ signal }) => getFeaturedCategoryCuration(libraryId, signal),
    enabled: Boolean(libraryId),
  });
