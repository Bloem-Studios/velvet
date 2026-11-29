import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useInfiniteScroll } from '../useInfiniteScroll';

const deferred = () => {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<void>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
};
let observers: { intersect: () => void; observe: ReturnType<typeof vi.fn> }[];
beforeEach(() => {
  vi.useFakeTimers();
  observers = [];
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe = vi.fn();
      unobserve = vi.fn();
      disconnect = vi.fn();
      constructor(callback: IntersectionObserverCallback) {
        observers.push({
          observe: this.observe,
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
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it.each(['resolve', 'reject'] as const)(
  'ignores a retired load %s after reset while its replacement is loading',
  async (outcome) => {
    const old = deferred();
    const current = deferred();
    const load = vi.fn().mockReturnValueOnce(old.promise).mockReturnValue(current.promise);
    const { result, unmount } = renderHook(() =>
      useInfiniteScroll({ loading: false, hasMore: true, onLoadMore: load })
    );
    act(() => result.current.sentinelRef(document.createElement('div')));
    act(() => observers.at(-1)!.intersect());
    act(() => result.current.reset());
    act(() => observers.at(-1)!.intersect());
    expect(load).toHaveBeenCalledTimes(2);
    await act(async () =>
      outcome === 'resolve' ? old.resolve() : old.reject(new Error('retired'))
    );
    expect(result.current.isAutoLoading).toBe(true);
    act(() => vi.advanceTimersByTime(1000));
    act(() => observers.at(-1)!.intersect());
    expect(load).toHaveBeenCalledTimes(2);
    await act(async () => current.resolve());
    expect(result.current.isAutoLoading).toBe(false);
    act(() => vi.advanceTimersByTime(800));
    act(() => observers.at(-1)!.intersect());
    expect(load).toHaveBeenCalledTimes(3);
    unmount();
  }
);

it('retires a load when the observer root changes and cancels owned cooldowns on unmount', async () => {
  const old = deferred();
  const current = deferred();
  const load = vi.fn().mockReturnValueOnce(old.promise).mockReturnValue(current.promise);
  const { result, rerender, unmount } = renderHook(
    ({ root }) => useInfiniteScroll({ root, loading: false, hasMore: true, onLoadMore: load }),
    { initialProps: { root: document.createElement('div') } }
  );
  act(() => result.current.sentinelRef(document.createElement('div')));
  act(() => observers.at(-1)!.intersect());
  rerender({ root: document.createElement('div') });
  act(() => observers.at(-1)!.intersect());
  expect(load).toHaveBeenCalledTimes(2);
  await act(async () => old.resolve());
  expect(result.current.isAutoLoading).toBe(true);
  await act(async () => current.resolve());
  expect(vi.getTimerCount()).toBe(1);
  unmount();
  expect(vi.getTimerCount()).toBe(0);
});

it('recovers after a synchronous load failure using the same cooldown as rejected loads', async () => {
  const load = vi
    .fn()
    .mockImplementationOnce(() => {
      throw new Error('load failed');
    })
    .mockResolvedValue(undefined);
  const { result, unmount } = renderHook(() =>
    useInfiniteScroll({ loading: false, hasMore: true, onLoadMore: load })
  );
  act(() => result.current.sentinelRef(document.createElement('div')));
  await act(async () => observers.at(-1)!.intersect());
  expect(result.current.isAutoLoading).toBe(false);
  act(() => vi.advanceTimersByTime(800));
  await act(async () => observers.at(-1)!.intersect());
  expect(load).toHaveBeenCalledTimes(2);
  unmount();
});
