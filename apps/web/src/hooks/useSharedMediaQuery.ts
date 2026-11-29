import { useSyncExternalStore } from 'react';

interface MediaQueryStore {
  subscribe: (listener: () => void) => () => void;
  getSnapshot: () => boolean;
}

const stores = new Map<string, MediaQueryStore>();

const canMatchMedia = () =>
  typeof window !== 'undefined' && typeof window.matchMedia === 'function';

const createStore = (query: string): MediaQueryStore => {
  const listeners = new Set<() => void>();
  let list: MediaQueryList | null = null;
  const notify = () => listeners.forEach((listener) => listener());
  return {
    subscribe: (listener) => {
      listeners.add(listener);
      if (!list && canMatchMedia()) {
        list = window.matchMedia(query);
        list.addEventListener('change', notify);
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0 && list) {
          list.removeEventListener('change', notify);
          list = null;
        }
      };
    },
    getSnapshot: () => {
      if (list) return list.matches;
      return canMatchMedia() ? window.matchMedia(query).matches : false;
    },
  };
};

/**
 * Like useMediaQuery, but every component reading the same query shares one MediaQueryList
 * listener. Use it in components rendered many times, such as scene cards in a grid.
 */
export function useSharedMediaQuery(query: string): boolean {
  let store = stores.get(query);
  if (!store) {
    store = createStore(query);
    stores.set(query, store);
  }
  return useSyncExternalStore(store.subscribe, store.getSnapshot, () => false);
}
