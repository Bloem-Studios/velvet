import { useCallback } from 'react';
import { useAppScrollSurface } from '../../app/context/AppScrollSurfaceContext';
import { useInfiniteScroll } from '../../hooks/useInfiniteScroll';

/** The part of a TanStack infinite query (or a hand-made pager) that continuous scroll needs. */
export interface ContinuousScrollPager {
  hasNextPage: boolean | undefined;
  isFetchingNextPage: boolean;
  /** A failed page stops the automatic loading, so a dead cursor is not asked for again and again. */
  isFetchNextPageError?: boolean;
  fetchNextPage: () => Promise<unknown>;
}

/**
 * How far below the visible part of the list the next page starts loading: about two screens, so a person
 * scrolling at reading speed never reaches the end of what is loaded.
 */
export const CONTINUOUS_SCROLL_MARGIN = '1600px 0px';

/**
 * Bloem: continuous scroll for a paged list. Rendered just after the list (next to its "Load more" button,
 * which stays as the fallback and the retry after a failed page), it loads the next page as the list's end
 * nears. The app scrolls inside `#main-content`, not the window, so the observer's root is that surface:
 * with the viewport as root the margin is clipped away and a page loads only once the end is on screen.
 */
export function ContinuousScroll({
  pager,
  onAutoLoad,
}: {
  pager: ContinuousScrollPager;
  /** Called before each automatic page load (e.g. to start a performance journey, as the button does). */
  onAutoLoad?: () => void;
}) {
  const root = useAppScrollSurface();
  const { fetchNextPage } = pager;
  const onLoadMore = useCallback(async () => {
    onAutoLoad?.();
    await fetchNextPage();
  }, [fetchNextPage, onAutoLoad]);
  const hasMore = Boolean(pager.hasNextPage) && !pager.isFetchNextPageError;
  const { sentinelRef } = useInfiniteScroll({
    loading: pager.isFetchingNextPage,
    hasMore,
    root,
    rootMargin: CONTINUOUS_SCROLL_MARGIN,
    onLoadMore,
  });
  // Without IntersectionObserver (an old browser, or jsdom in tests) the list keeps its "Load more" button.
  if (!hasMore || typeof IntersectionObserver === 'undefined') return null;
  return <div ref={sentinelRef} aria-hidden="true" data-testid="continuous-scroll" className="h-px w-full" />;
}
