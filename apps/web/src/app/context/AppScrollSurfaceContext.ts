import { createContext, useContext } from 'react';

export const AppScrollSurfaceContext = createContext<HTMLElement | null>(null);

export const useAppScrollSurface = (): HTMLElement | null => useContext(AppScrollSurfaceContext);
