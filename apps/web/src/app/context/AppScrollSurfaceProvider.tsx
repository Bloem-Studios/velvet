import React from 'react';

import { AppScrollSurfaceContext } from './AppScrollSurfaceContext';

interface AppScrollSurfaceProviderProps {
  children: React.ReactNode;
  scrollElement: HTMLElement | null;
}

export const AppScrollSurfaceProvider: React.FC<AppScrollSurfaceProviderProps> = ({
  children,
  scrollElement,
}) => (
  <AppScrollSurfaceContext.Provider value={scrollElement}>
    {children}
  </AppScrollSurfaceContext.Provider>
);
