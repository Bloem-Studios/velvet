import type { ReactNode } from 'react';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { QueryClientProvider, useQuery } from '@tanstack/react-query';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { useSessionHistory } from '../../../hooks/useSessionHistory';
import { savePlaybackProgress } from '../../../modules/playback/playbackProgressReporting';
import { useScenePlayback } from '../../../modules/playback/useScenePlayback';
import { retireOfflineAccount } from '../../../modules/user-data/accountState';
import { recordSceneView } from '../../../modules/user-data/viewingHistory';
import { queryClient } from '../../../platform/query/client';
import { playlistFoldersQueryOptions } from '../../../platform/query/playlistFoldersQueryOptions';
import { playlistsQueryOptions } from '../../../platform/query/playlistQueryOptions';
import { SessionAuthProvider, useSessionAuth } from '../SessionAuthProvider';

vi.mock('../../../config/runtime', () => ({
  configService: { getConfigSync: () => ({ VITE_DISABLE_AUTH: 'false' }) },
}));
vi.mock('../../../utils/favorites', () => ({ hydrateFavoritesCache: async () => undefined }));
vi.mock('../../../utils/userPreferences', () => ({
  loadPreferencesFromCore: async () => undefined,
}));
vi.mock('../../../platform/velvet/playbackLifecycleSdk', () => ({
  recordPlaybackActivity: async () => ({ sequence: 1, kind: 'progress' }),
}));

const users = [
  { id: 'first', sub: 'first', accountPin: 'a'.repeat(64), name: 'First', email: '' },
  { id: 'second', sub: 'second', accountPin: 'b'.repeat(64), name: 'Second', email: '' },
];
const resumePath = '/api/v1/libraries/library/scenes/scene/resume';
const viewedAt = '2026-11-01T00:00:00Z';
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>
    <SessionAuthProvider>{children}</SessionAuthProvider>
  </QueryClientProvider>
);

function mountTab() {
  let sharedSession = 0;
  let firstAccountPin = users[0].accountPin;
  let rotateAgainOnResume = false;
  let resumeGate: Promise<void> | undefined;
  let verificationGate: Promise<void> | undefined;
  const resumeWrites: number[] = [];
  const historyWrites = vi.fn();
  const resumeRefused = vi.fn();
  const requests = vi.fn(async (input: string | Request, init?: RequestInit) => {
    const method = input instanceof Request ? input.method : (init?.method ?? 'GET');
    const { pathname, searchParams } = new URL(
      input instanceof Request ? input.url : input,
      window.location.origin
    );
    const active = sharedSession;
    const user = active === 0 ? { ...users[0], accountPin: firstAccountPin } : users[active];
    if (pathname === '/auth/user') {
      if (active === 1 && init?.cache !== 'no-store') await verificationGate;
      return Response.json({ authenticated: true, user });
    }
    if (pathname === '/api/v1/system/info')
      return Response.json({ userData: { available: true, enabled: true } });
    const json = (body: unknown) =>
      Response.json(body, {
        headers: {
          'Velvet-Account': user.accountPin,
          'Velvet-Clear-Generations': 'history=0, resume=0, playlists=0',
        },
      });
    if (pathname === '/api/v1/user-data')
      return json({ clearGenerations: { history: 0, resume: 0, playlists: 0 } });
    if (pathname === '/api/v1/history')
      return json({ items: [{ sceneId: user.id, viewedAt, playCount: 1 }] });
    if (pathname.startsWith('/api/v1/history/')) {
      historyWrites();
      return json({});
    }
    if (pathname === '/api/v1/playlists')
      return json({
        items: [
          { id: 'list', name: user.name, itemCount: 0, createdAt: viewedAt, updatedAt: viewedAt },
        ],
      });
    if (pathname === resumePath && method === 'GET') {
      if (active === 1) await resumeGate;
      return json({
        positionMs: active === 0 ? 10_000 : 30_000,
        durationMs: 100_000,
        updatedAt: viewedAt,
      });
    }
    if (pathname === resumePath && method === 'PUT') {
      const sent = searchParams.get('expectedAccount');
      if (rotateAgainOnResume && sent === firstAccountPin) {
        firstAccountPin = 'd'.repeat(64);
        rotateAgainOnResume = false;
      }
      if (sent !== (active === 0 ? firstAccountPin : user.accountPin)) {
        resumeRefused();
        return Response.json(
          { error: { code: 'account_mismatch', message: 'Wrong session.' } },
          { status: 409 }
        );
      }
      const body = await (input as Request).json();
      resumeWrites.push(body.positionMs);
      return json(body);
    }
    return json({ items: [] });
  });
  vi.stubGlobal('fetch', requests);
  const tab = renderHook(
    () => {
      const session = useSessionAuth();
      const history = useSessionHistory();
      const playlists = useQuery({ ...playlistsQueryOptions(), enabled: !session.isLoading });
      const folders = useQuery({ ...playlistFoldersQueryOptions(), enabled: !session.isLoading });
      const resume = useScenePlayback({
        sceneId: 'scene',
        libraryId: 'library',
        durationSeconds: 100,
        surface: 'flat',
      });
      return { session, history: history.history, playlists, folders, resume };
    },
    { wrapper }
  );
  return {
    ...tab,
    selectSecondAccount: () => {
      sharedSession = 1;
    },
    rotateFirstAccountPin: (rotateAgain: boolean) => {
      firstAccountPin = 'c'.repeat(64);
      rotateAgainOnResume = rotateAgain;
    },
    holdSecondResume: (gate: Promise<void>) => {
      resumeGate = gate;
    },
    holdVerification: (gate: Promise<void>) => {
      verificationGate = gate;
    },
    resumeWrites,
    historyWrites,
    resumeRefused,
  };
}

type Tab = ReturnType<typeof mountTab>;
const historyIds = (tab: Tab) => tab.result.current.history.map(({ id }) => id);
const firstAccountReady = (tab: Tab) =>
  waitFor(() => {
    expect(historyIds(tab)).toEqual(['first']);
    expect(tab.result.current.playlists.data?.[0]?.name).toBe('First');
    expect(tab.result.current.folders.data?.[0]?.name).toBe('First');
    expect(tab.result.current.resume.startSeconds).toBe(10);
  });

beforeEach(() => {
  queryClient.clear();
  retireOfflineAccount();
  localStorage.clear();
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  retireOfflineAccount();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('rolls back an optimistic view and checks the session when the shared cookie has changed', async () => {
  const tab = mountTab();
  await firstAccountReady(tab);
  const verify = Promise.withResolvers<void>();
  tab.holdVerification(verify.promise);
  tab.selectSecondAccount();
  try {
    act(() => {
      recordSceneView({ sceneId: 'optimistic', positionSeconds: 15 });
    });
    expect(historyIds(tab)).toContain('optimistic');
    await waitFor(() => {
      expect(historyIds(tab)).toEqual(['first']);
      expect(tab.result.current.session.isLoading).toBe(true);
    });
  } finally {
    verify.resolve();
  }
  await waitFor(() => expect(tab.result.current.session.user?.id).toBe('second'));
  expect(tab.historyWrites).not.toHaveBeenCalled();
});

it('quietly drops a bound resume refusal and checks the session', async () => {
  const warn = vi.spyOn(console, 'warn');
  const tab = mountTab();
  await firstAccountReady(tab);
  tab.selectSecondAccount();
  await act(() => savePlaybackProgress('scene', 15, 100, { libraryId: 'library' }));
  expect(tab.resumeRefused).toHaveBeenCalledOnce();
  expect(warn).not.toHaveBeenCalled();
  await waitFor(() => expect(tab.result.current.session.user?.id).toBe('second'));
  expect(tab.resumeWrites).toEqual([]);
});

it.each([
  { rotatesAgain: false, refused: 1, saved: [15_000] },
  { rotatesAgain: true, refused: 2, saved: [] },
])(
  'retries resume once after a same-account pin refresh (rotates again: $rotatesAgain)',
  async ({ rotatesAgain, refused, saved }) => {
    const warn = vi.spyOn(console, 'warn');
    const tab = mountTab();
    await firstAccountReady(tab);
    tab.rotateFirstAccountPin(rotatesAgain);
    await act(() => savePlaybackProgress('scene', 15, 100, { libraryId: 'library' }));
    expect(tab.resumeRefused).toHaveBeenCalledTimes(refused);
    expect(tab.resumeWrites).toEqual(saved);
    expect(warn).not.toHaveBeenCalled();
  }
);

it('replaces history, playlists and resume after a broadcast and drops progress from the old player', async () => {
  const tab = mountTab();
  await firstAccountReady(tab);
  const previous = tab.result.current;
  const resume = Promise.withResolvers<void>();
  tab.holdSecondResume(resume.promise);
  tab.selectSecondAccount();
  const otherTab = new BroadcastChannel('velvet-account');
  otherTab.postMessage({ type: 'account-changed' });
  otherTab.close();
  try {
    await waitFor(() => expect(tab.result.current.session.user?.id).toBe('second'));
    await act(() =>
      savePlaybackProgress('scene', 15, 100, {
        libraryId: 'library',
        ...previous.resume,
      })
    );
    expect.soft(tab.resumeWrites).toEqual([]);
    expect.soft(tab.result.current.resume.ready).toBe(false);
    expect.soft(tab.result.current.resume.startSeconds).toBeUndefined();
    expect
      .soft(
        queryClient
          .getQueryCache()
          .getAll()
          .some(
            (query) =>
              query.state.data === previous.playlists.data ||
              query.state.data === previous.folders.data
          )
      )
      .toBe(false);
  } finally {
    resume.resolve();
  }
  await waitFor(() => {
    expect(historyIds(tab)).toEqual(['second']);
    expect(tab.result.current.playlists.data?.[0]?.name).toBe('Second');
    expect(tab.result.current.folders.data?.[0]?.name).toBe('Second');
    expect(tab.result.current.resume.startSeconds).toBe(30);
  });
  await act(() =>
    savePlaybackProgress('scene', 35, 100, {
      libraryId: 'library',
      ...tab.result.current.resume,
    })
  );
  expect(tab.resumeWrites).toEqual([35_000]);
});
