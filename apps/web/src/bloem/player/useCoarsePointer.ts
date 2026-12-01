import { useEffect, useState } from 'react';

const QUERY = '(pointer: coarse)';

/** Bloem: whether the primary pointer is a finger (touch layout: bottom-sheet menus, no volume slider). */
export const useCoarsePointer = (): boolean => {
  const [coarse, setCoarse] = useState(
    () =>
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia(QUERY).matches
  );
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return;
    const query = window.matchMedia(QUERY);
    const update = () => setCoarse(query.matches);
    query.addEventListener?.('change', update);
    return () => query.removeEventListener?.('change', update);
  }, []);
  return coarse;
};
