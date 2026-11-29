// src/context/SurfaceProvider.tsx
import React, {
  createContext,
  useContext,
  useState,
  useCallback,
  useMemo,
  type ReactNode,
} from 'react';

export type SurfaceMode = 'desktop' | 'sfw' | 'vr';

const SURFACE_MODE_KEY = 'surfaceMode';
// The Big Screen surface was removed; a browser that saved it opens desktop.
const RETIRED_SURFACE_MODE = 'bigscreen';

const readStoredSurfaceMode = (): SurfaceMode => {
  try {
    const stored = localStorage.getItem(SURFACE_MODE_KEY);
    if (stored === 'sfw' || stored === 'vr') return stored;
    if (stored === RETIRED_SURFACE_MODE) localStorage.setItem(SURFACE_MODE_KEY, 'desktop');
  } catch {
    // Storage can be blocked (private mode, site data off); the standard surface still opens.
  }
  return 'desktop';
};

interface SurfaceContextValue {
  surfaceMode: SurfaceMode;
  setSurfaceMode: (mode: SurfaceMode) => void;
}

const SurfaceContext = createContext<SurfaceContextValue>({
  surfaceMode: 'desktop',
  setSurfaceMode: () => {},
});

// eslint-disable-next-line react-refresh/only-export-components
export const useSurface = () => useContext(SurfaceContext);

export const SurfaceProvider: React.FC<{ children: ReactNode }> = ({ children }) => {
  const [surfaceMode, setSurfaceModeState] = useState<SurfaceMode>(readStoredSurfaceMode);

  const setSurfaceMode = useCallback((mode: SurfaceMode) => {
    setSurfaceModeState(mode);
    localStorage.setItem(SURFACE_MODE_KEY, mode);
  }, []);

  const value = useMemo(() => ({ surfaceMode, setSurfaceMode }), [surfaceMode, setSurfaceMode]);

  return <SurfaceContext.Provider value={value}>{children}</SurfaceContext.Provider>;
};
