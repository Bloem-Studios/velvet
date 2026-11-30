import { QueryClient } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  getCurrentLibraryId,
  reloadCurrentLibraryFromStorage,
  setCurrentLibraryId,
  switchCurrentLibrary,
} from '../currentLibrary';
import { accountSubject } from '../../platform/query/accountSubject';
import { effectiveClientPolicyQueryOptions } from '../../platform/query/clientPolicyQueryOptions';
import { queryKeys } from '../../platform/query/keys';

const viewer = { id: 'viewer', sub: 'viewer', issuer: 'https://id.example' };

const policyJson = (libraryId: string) => ({
  version: 'v1',
  environment: 'production',
  revision: 1,
  expiresAt: new Date(Date.now() + 60_000).toISOString(),
  cacheTtlSeconds: 60,
  appliedScopes: [`library:${libraryId}`],
  rules: {
    imagesAllowed: true,
    galleriesAllowed: true,
    originalMediaAllowed: true,
    downloadsAllowed: false,
    offlineStorageAllowed: false,
    castingAllowed: false,
    externalPlaybackAllowed: false,
    immersivePlaybackAllowed: false,
    passthroughAllowed: false,
    mixedRealityAllowed: false,
    spatialSensingAllowed: false,
    interactiveDevicesAllowed: false,
    maxDownloadItems: 1,
    maxDownloadBytes: 1,
    downloadRetentionHours: 1,
    maxPlaybackWidth: 3840,
    maxPlaybackHeight: 2160,
    maxPlaybackBitrate: 100_000_000,
    allowedRenditionClasses: ['stream'],
  },
});

const policyKey = (libraryId: string) =>
  effectiveClientPolicyQueryOptions(libraryId, 'web', accountSubject(viewer) ?? '').queryKey;

// Policy answers wait until the test releases them, per library.
const pending = new Map<string, () => void>();
const policyRequests: string[] = [];

describe('switchCurrentLibrary', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    setCurrentLibraryId('main');
    pending.clear();
    policyRequests.length = 0;
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(queryKeys.session(), viewer);
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(
        input instanceof Request ? input.url : String(input),
        window.location.origin
      );
      if (url.pathname !== '/api/v1/client-policy') return new Response(null, { status: 404 });
      const libraryId = url.searchParams.get('libraryId') ?? '';
      policyRequests.push(libraryId);
      await new Promise<void>((resolve) => pending.set(libraryId, resolve));
      return Response.json(policyJson(libraryId));
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it('loads the new library’s client policy before switching to it', async () => {
    const switching = switchCurrentLibrary(client, 'vr');
    await vi.waitFor(() => expect(policyRequests).toEqual(['vr']));
    // Still the old library: the provider would have no policy for the new one yet.
    expect(getCurrentLibraryId()).toBe('main');
    pending.get('vr')!();
    await switching;
    expect(getCurrentLibraryId()).toBe('vr');
    expect(client.getQueryData(policyKey('vr'))).toMatchObject({ revision: 1 });
  });

  it('switches at once when the policy is already cached', async () => {
    client.setQueryData(policyKey('vr'), policyJson('vr'));
    await switchCurrentLibrary(client, 'vr');
    expect(getCurrentLibraryId()).toBe('vr');
    expect(policyRequests).toEqual([]);
  });

  it('switches without a policy read when nobody is signed in', async () => {
    client.setQueryData(queryKeys.session(), null);
    await switchCurrentLibrary(client, 'vr');
    expect(getCurrentLibraryId()).toBe('vr');
    expect(policyRequests).toEqual([]);
  });

  it('lets a later switch win over one still waiting', async () => {
    const first = switchCurrentLibrary(client, 'vr');
    await vi.waitFor(() => expect(policyRequests).toEqual(['vr']));
    // Back to the library already shown, before the first policy answers.
    await switchCurrentLibrary(client, 'main');
    pending.get('vr')!();
    await first;
    expect(getCurrentLibraryId()).toBe('main');
  });

  it('switches anyway when the policy does not answer in time', async () => {
    vi.useFakeTimers();
    const switching = switchCurrentLibrary(client, 'vr');
    await vi.advanceTimersByTimeAsync(2_000);
    await switching;
    expect(getCurrentLibraryId()).toBe('vr');
  });
});
