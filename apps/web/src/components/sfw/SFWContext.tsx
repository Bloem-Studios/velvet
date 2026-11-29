// src/components/sfw/SFWContext.tsx
// Separated into its own file to satisfy react-refresh/only-export-components rule.
import { createContext, useContext } from 'react';

export interface SFWSearchContextValue {
  searchQuery: string;
}

export const SFWSearchContext = createContext<SFWSearchContextValue>({ searchQuery: '' });

export const useSFWSearch = () => useContext(SFWSearchContext);

/**
 * Surface mode key for localStorage — shared with the future SurfaceProvider (Plan 1).
 * When Plan 1 is implemented, this component should use `useSurface()` from SurfaceProvider instead.
 */
const SURFACE_MODE_KEY = 'surfaceMode';

export const setSFWSurfaceMode = (mode: string) => {
  localStorage.setItem(SURFACE_MODE_KEY, mode);
};
