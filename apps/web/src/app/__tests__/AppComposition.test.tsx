import React from 'react';
import { render, screen } from '@testing-library/react';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AppProviders } from '../AppProviders';
import { AppDetectors } from '../AppDetectors';
import { AppRoutes } from '../AppRoutes';

vi.mock('../../modules/jellyfin/hooks/useJellyfinMode', () => ({
  useJellyfinMode: () => ({ isJellyfinMode: false, isMobileApp: false }),
}));

vi.mock('../../modules/webxr/hooks/useVRHeadsetDetection', () => ({
  useVRHeadsetDetection: vi.fn(),
}));

vi.mock('../context/SessionAuthProvider', () => ({
  SessionAuthProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  useSessionAuth: () => ({ isAuthenticated: false }),
}));

vi.mock('../context/ClientPolicyProvider', () => ({
  ClientPolicyProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('../context/SettingsProvider', () => ({
  SettingsProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('../context/SurfaceProvider', () => ({
  SurfaceProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('../context/HapticProvider', () => ({
  HapticProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('../context/FavoritesProvider', () => ({
  FavoritesProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('@tanstack/react-query-persist-client', () => ({
  PersistQueryClientProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock('../../utils/userPreferences', async () => {
  const actual = await vi.importActual<typeof import('../../utils/userPreferences')>(
    '../../utils/userPreferences'
  );

  return {
    ...actual,
  };
});

describe('App composition modules', () => {
  beforeEach(() => {
    const storage = {
      getItem: vi.fn(() => null),
      setItem: vi.fn(),
      removeItem: vi.fn(),
      clear: vi.fn(),
    };

    Object.defineProperty(window, 'localStorage', {
      value: storage,
      configurable: true,
      writable: true,
    });
  });

  it('renders provider children through AppProviders', () => {
    render(
      <AppProviders>
        <div>Provider child</div>
      </AppProviders>
    );

    expect(screen.getByText('Provider child')).toBeTruthy();
  });

  it('renders detector children through AppDetectors', async () => {
    render(
      <TanStackRouterTestProvider>
        <AppDetectors>
          <div>Detector child</div>
        </AppDetectors>
      </TanStackRouterTestProvider>
    );

    expect(await screen.findByText('Detector child')).toBeTruthy();
  });

  it('exports the AppRoutes component', () => {
    expect(typeof AppRoutes).toBe('function');
  });
});

vi.mock('../context/CollectionsProvider', () => ({
  CollectionsProvider: ({ children }: { children: React.ReactNode }) => children,
  useCollectionsAvailability: () => ({ available: true, isLoading: false }),
}));

vi.mock('../context/SceneCardProgressProvider', () => ({
  SceneCardProgressProvider: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock('../../components/ReleaseFollowingPoller', () => ({ default: () => null }));
