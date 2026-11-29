import { createContext, useContext, useLayoutEffect } from 'react';
import { useSharedMediaQuery } from '../../hooks/useSharedMediaQuery';

export type MotionPreference = 'device' | 'reduce' | 'allow';

export const ReducedMotionContext = createContext(false);

export const useReducedMotion = (): boolean => useContext(ReducedMotionContext);

/** Resolves the Web presentation policy's motion value for every surface, including portals. */
export function useWebMotionPolicy(preference: MotionPreference = 'device'): boolean {
  const deviceReducesMotion = useSharedMediaQuery('(prefers-reduced-motion: reduce)');
  const reducedMotion = preference === 'device' ? deviceReducesMotion : preference === 'reduce';

  useLayoutEffect(() => {
    const root = document.documentElement;
    root.dataset.motion = reducedMotion ? 'reduce' : 'allow';
    return () => {
      delete root.dataset.motion;
    };
  }, [reducedMotion]);

  useLayoutEffect(() => {
    try {
      const storage = window.localStorage;
      const oldKey = 'velvet.home.bannerMotion';
      if (storage.getItem(oldKey) !== null) storage.removeItem(oldKey);
    } catch {
      // The retired setting is ignored even if the browser won't let us remove it.
    }
  }, []);

  return reducedMotion;
}
