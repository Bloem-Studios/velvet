import { describe, expect, it, vi } from 'vitest';

import {
  configureServerStorage,
  createServerStorageBoundary,
  serverStorage,
} from '../storage-boundary.js';

describe('server storage boundary', () => {
  it('uses no-op adapters when no persistent store is available', async () => {
    const boundary = createServerStorageBoundary({
      store: { isConnected: false },
    });

    expect(boundary.hasPersistentStore).toBe(false);
    expect(boundary.unavailableRoles).toEqual([
      'keyValueStore',
      'userDataStore',
      'playbackStore',
      'cleanupStore',
    ]);
    expect(await boundary.keyValueStore.get('session')).toBeNull();
    await expect(boundary.keyValueStore.set('session', {})).resolves.toBeUndefined();
    expect(boundary.userDataStore.getPlaylists('user-1')).toEqual([]);
    expect(boundary.playbackStore.getAllPlaybackProgress('user-1')).toEqual(new Map());
    expect(boundary.cleanupStore.cleanupOldPlaybackProgress()).toEqual({
      deleted: 0,
      remaining: 0,
    });
  });

  it('uses the connected persistent store for every storage role', () => {
    const store = {
      isConnected: true,
      get: vi.fn(),
      getUserData: vi.fn(),
      getAllPlaybackProgress: vi.fn(),
      cleanupOldPlaybackProgress: vi.fn(),
    };
    const boundary = createServerStorageBoundary({ store });

    expect(boundary.hasPersistentStore).toBe(true);
    expect(boundary.unavailableRoles).toEqual([]);
    expect(boundary.keyValueStore).toBe(store);
    expect(boundary.userDataStore).toBe(store);
    expect(boundary.playbackStore).toBe(store);
    expect(boundary.cleanupStore).toBe(store);
  });

  it('wires individual roles and reports only the remaining no-op roles', () => {
    const keyValueStore = { get: vi.fn() };
    const boundary = createServerStorageBoundary({ keyValueStore });

    expect(boundary.hasPersistentStore).toBe(true);
    expect(boundary.keyValueStore).toBe(keyValueStore);
    expect(boundary).not.toHaveProperty('deviceTokenStore');
    expect(boundary.unavailableRoles).toEqual(['userDataStore', 'playbackStore', 'cleanupStore']);
  });

  it('lets modules that destructured the singleton at import time see later configuration', async () => {
    const { keyValueStore } = serverStorage;
    const configuredKeyValue = { get: vi.fn(async () => 'cached') };

    try {
      configureServerStorage({ keyValueStore: configuredKeyValue });

      expect(serverStorage.hasPersistentStore).toBe(true);
      expect(await keyValueStore.get('key')).toBe('cached');
    } finally {
      configureServerStorage();
    }

    expect(await keyValueStore.get('key')).toBeNull();
  });
});
