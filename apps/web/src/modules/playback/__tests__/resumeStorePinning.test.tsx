import React from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: async () => true,
  getAuthenticatedSessionUser: async () => ({ id: 'viewer', sub: 'viewer' }),
}));
vi.mock('../../../platform/velvet/canonicalScenesSdk', () => ({
  getCanonicalScene: vi.fn(),
  listSceneMarkers: vi.fn(),
}));
vi.mock('../../../platform/velvet/playbackLifecycleSdk', () => ({
  recordPlaybackActivity: vi.fn(async () => ({ sequence: 1, kind: 'progress' })),
  getPlaybackActivity: vi.fn(async () => undefined),
}));

import { queryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { readUserDataCapability } from '../../../platform/velvet/userDataCapability';
import { useScenePlayback } from '../useScenePlayback';
import {
  reportPlaybackStarted,
  reportPlaybackStopped,
  savePlaybackProgress,
} from '../playbackProgressReporting';
import { observeOfflineAccount } from '../../user-data/accountState';
import { accountSubject } from '../../../platform/query/accountSubject';
import { playbackProgressCollection } from '../../user-data/localUserDataCollections';
import { loadLocalPlaybackProgress } from '../../user-data/localPlaybackProgress';

const json = (value: unknown, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });

const RESUME_PATH = '/api/v1/libraries/library-1/scenes/scene-1/resume';

// Core during the legacy user-data handoff: system info may still say available,
// but the resume read answers 503 user_data_unavailable until the import finishes.
const stubCore = () => {
  const state = { handoffDone: false };
  const resumeWrites: unknown[] = [];
  const fetchMock = vi.fn(async (request: Request) => {
    const { pathname } = new URL(request.url);
    if (pathname === '/api/v1/system/info') return json({ userData: { available: true } });
    if (pathname === RESUME_PATH && request.method === 'GET') {
      return state.handoffDone
        ? json({ positionMs: 1_800_000, durationMs: 3_600_000, updatedAt: '' })
        : json({ error: { code: 'user_data_unavailable', message: 'Unavailable' } }, 503);
    }
    if (pathname === RESUME_PATH && request.method === 'PUT') {
      resumeWrites.push(await request.json());
      return json({ positionMs: 0, durationMs: 0, updatedAt: '' });
    }
    return json({});
  });
  vi.stubGlobal('fetch', fetchMock);
  return { state, resumeWrites };
};

const clearBrowserProgress = () =>
  Promise.all(
    playbackProgressCollection.toArray.map((item) =>
      playbackProgressCollection.delete(item.sceneId)
    )
  );

const renderScenePlayback = (
  handoff: { handoffSeconds?: number; handoffKeepsSavedResume?: boolean } = {}
) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(
    () =>
      useScenePlayback({
        sceneId: 'scene-1',
        libraryId: 'library-1',
        durationSeconds: 3600,
        surface: 'flat',
        ...handoff,
      }),
    { wrapper }
  );
};

describe('a playback session that read its resume from this browser', () => {
  beforeEach(() => {
    observeOfflineAccount(accountSubject({ id: 'viewer', sub: 'viewer' }));
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
  });
  afterEach(async () => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    queryClient.clear();
    await clearBrowserProgress();
    localStorage.clear();
  });

  it('keeps writing to this browser after Core user data becomes available mid-session', async () => {
    const core = stubCore();
    const { result } = renderScenePlayback();
    await waitFor(() => expect(result.current.ready).toBe(true));
    const context = { libraryId: 'library-1', keepSavedResume: result.current.keepSavedResume };

    // The handoff finishes and the 30-second capability cache expires.
    core.state.handoffDone = true;
    await queryClient.invalidateQueries({ queryKey: queryKeys.userDataCapability() });
    expect(await readUserDataCapability()).toBe(true);

    await reportPlaybackStarted('scene-1', 0, 3600, context);
    await savePlaybackProgress('scene-1', 3, 3600, context);
    await reportPlaybackStopped('scene-1', 5, 3600, context);

    expect(core.resumeWrites).toEqual([]);
    expect(await loadLocalPlaybackProgress('unavailable')).toEqual([
      expect.objectContaining({ sceneId: 'scene-1', positionSeconds: 5 }),
    ]);
  });

  it('hands the browser pin to the mini player and back to the scene page', async () => {
    const core = stubCore();
    const page = renderScenePlayback();
    await waitFor(() => expect(page.result.current.ready).toBe(true));
    core.state.handoffDone = true;
    await queryClient.invalidateQueries({ queryKey: queryKeys.userDataCapability() });

    // The mini player carries the page's flag and hands it back on return.
    const returned = renderScenePlayback({
      handoffSeconds: 95,
      handoffKeepsSavedResume: page.result.current.keepSavedResume,
    });
    const context = {
      libraryId: 'library-1',
      keepSavedResume: returned.result.current.keepSavedResume,
    };
    await savePlaybackProgress('scene-1', 100, 3600, context);

    expect(core.resumeWrites).toEqual([]);
  });
});
