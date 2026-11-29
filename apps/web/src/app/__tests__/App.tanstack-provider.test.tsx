import React from 'react';
import { render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const queryClientProviderSpy = vi.fn();
const createQueryPersistenceOptionsSpy = vi.fn(() => ({ persister: 'persist-options' }));

vi.mock('@tanstack/react-query', () => ({
  QueryClient: class QueryClient {
    setQueryDefaults() {}
  },
}));

vi.mock('@tanstack/react-query-persist-client', () => ({
  PersistQueryClientProvider: ({
    children,
    client,
    persistOptions,
  }: {
    children: React.ReactNode;
    client: unknown;
    persistOptions: unknown;
  }) => {
    queryClientProviderSpy({ client, persistOptions });
    return <div data-testid="query-persist-provider">{children}</div>;
  },
}));

vi.mock('../../platform/query/persistence', () => ({
  createQueryPersistenceOptions: createQueryPersistenceOptionsSpy,
}));

vi.mock('../context/SessionAuthProvider', () => ({
  SessionAuthProvider: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  useSessionAuth: () => ({ isAuthenticated: false }),
}));
vi.mock('../context/ClientPolicyProvider', () => ({
  ClientPolicyProvider: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock('../context/SettingsProvider', () => ({
  SettingsProvider: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock('../context/SurfaceProvider', () => ({
  SurfaceProvider: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock('../context/HapticProvider', () => ({
  HapticProvider: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock('../../components/Layout', () => ({ default: () => <div>Layout</div> }));
vi.mock('../../components/PrivateRoute', () => ({
  default: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock('../../components/ScrollToTop', () => ({ default: () => null }));
vi.mock('../../components/ErrorBoundary', () => ({
  default: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));
vi.mock('../../modules/jellyfin/hooks/useJellyfinMode', () => ({
  useJellyfinMode: () => ({ isJellyfinMode: false, isMobileApp: false }),
}));
vi.mock('../../modules/webxr/hooks/useVRHeadsetDetection', () => ({
  useVRHeadsetDetection: () => ({}),
}));
vi.mock('../../utils/userPreferences', () => ({
  getUserPreferences: () => ({ recommendationMode: 'off' }),
}));

describe('App QueryClientProvider', () => {
  beforeEach(() => {
    queryClientProviderSpy.mockReset();
    createQueryPersistenceOptionsSpy.mockClear();
  });

  it('mounts PersistQueryClientProvider as the app data provider', async () => {
    const { default: App } = await import('../App');

    render(<App />);

    expect(await screen.findByTestId('query-persist-provider')).toBeTruthy();
    expect(queryClientProviderSpy).toHaveBeenCalledTimes(1);
    expect(queryClientProviderSpy.mock.calls[0][0].persistOptions).toEqual({
      persister: 'persist-options',
    });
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
