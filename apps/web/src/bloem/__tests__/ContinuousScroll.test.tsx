import { act, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { AppScrollSurfaceContext } from '../../app/context/AppScrollSurfaceContext';
import { CONTINUOUS_SCROLL_MARGIN, ContinuousScroll } from '../scroll/ContinuousScroll';

let observers: { options: IntersectionObserverInit | undefined; intersect: () => void }[];
beforeEach(() => {
  observers = [];
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe = vi.fn();
      unobserve = vi.fn();
      disconnect = vi.fn();
      constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        observers.push({
          options,
          intersect: () =>
            callback(
              [{ isIntersecting: true } as IntersectionObserverEntry],
              this as unknown as IntersectionObserver
            ),
        });
      }
    }
  );
});
afterEach(() => vi.unstubAllGlobals());

const pager = (over: Partial<Parameters<typeof ContinuousScroll>[0]['pager']> = {}) => ({
  hasNextPage: true,
  isFetchingNextPage: false,
  isFetchNextPageError: false,
  fetchNextPage: vi.fn().mockResolvedValue(undefined),
  ...over,
});

it('loads the next page when the end of the list nears, observing the app scroll surface', async () => {
  const surface = document.createElement('main');
  const p = pager();
  const onAutoLoad = vi.fn();
  render(
    <AppScrollSurfaceContext.Provider value={surface}>
      <ContinuousScroll pager={p} onAutoLoad={onAutoLoad} />
    </AppScrollSurfaceContext.Provider>
  );
  expect(screen.getByTestId('continuous-scroll')).toBeInTheDocument();
  const observer = observers.at(-1)!;
  expect(observer.options).toEqual({ root: surface, rootMargin: CONTINUOUS_SCROLL_MARGIN });
  await act(async () => observer.intersect());
  expect(onAutoLoad).toHaveBeenCalledTimes(1);
  expect(p.fetchNextPage).toHaveBeenCalledTimes(1);
});

it.each([
  ['there is no next page', { hasNextPage: false }],
  ['the last page failed', { isFetchNextPageError: true }],
])('renders nothing when %s', (_, over) => {
  render(<ContinuousScroll pager={pager(over)} />);
  expect(screen.queryByTestId('continuous-scroll')).toBeNull();
});

it('does not ask for a page while one is loading', async () => {
  const p = pager({ isFetchingNextPage: true });
  render(<ContinuousScroll pager={p} />);
  await act(async () => observers.at(-1)!.intersect());
  expect(p.fetchNextPage).not.toHaveBeenCalled();
});
