import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useCanonicalPlaybackSource } from '../useCanonicalPlaybackSource';
import {
  acquirePlaybackSession,
  markPlaybackSessionDead,
} from '../../platform/velvet/playbackSessions';
import {
  PlaybackRestartRequiredError,
  clearPlaybackRestartBudgets,
  recordPlaybackSessionRestartRequired,
} from '../../platform/velvet/playbackRestart';

vi.mock('../../platform/velvet/playbackSessions', () => ({
  acquirePlaybackSession: vi.fn(),
  markPlaybackSessionDead: vi.fn(),
}));

const plan = {
  sessionId: 'session-2',
  masterManifestUrl: '/api/v1/playback-sessions/session-2/master.m3u8',
};

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  clearPlaybackRestartBudgets();
});

const sessionPlan = (index: number) => ({
  sessionId: `session-${index}`,
  masterManifestUrl: `/api/v1/playback-sessions/session-${index}/master.m3u8`,
});

const restartRequiredFetch = () =>
  vi.fn().mockImplementation(() =>
    Promise.resolve(
      new Response(JSON.stringify({ error: { code: 'playback_restart_required' } }), {
        status: 409,
        headers: { 'Content-Type': 'application/json' },
      })
    )
  );

it('replaces each failed session once, keeps the budget across replacements, and stops at two', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({
      sceneId: 'scene',
      editionId: 'e',
      presentationId: 'p',
      renditionId: 'r',
    })
  );
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-1'));

  // One stall reports twice (the error, then the error of a reload): one replacement.
  let first = false;
  let second = false;
  await act(async () => {
    [first, second] = await Promise.all([
      result.current.handleSourceFailure(),
      result.current.handleSourceFailure(),
    ]);
  });
  expect(first && second).toBe(true);
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-2'));
  // The same dead session reporting again (a frozen resume target re-attaching) is not replaced again.
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(2);

  await act(async () => {
    await result.current.handleSourceFailure();
  });
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-3'));

  // The budget survived both replacements: a third stall is shown, not replaced.
  let third = true;
  await act(async () => {
    third = await result.current.handleSourceFailure();
  });
  expect(third).toBe(false);
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(3);

  // The viewer's own retry starts a fresh budget.
  act(() => result.current.retry());
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-4'));
  let afterRetry = false;
  await act(async () => {
    afterRetry = await result.current.handleSourceFailure();
  });
  expect(afterRetry).toBe(true);
});

it('lets the player recover a session that does not need a restart', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('#EXTM3U\n', { status: 200 })));
  vi.mocked(acquirePlaybackSession).mockReturnValue({
    ready: Promise.resolve(sessionPlan(1) as never),
    release: vi.fn(),
  });
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({ sceneId: 'scene', editionId: 'e' })
  );
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-1'));
  let replacing = true;
  await act(async () => {
    replacing = await result.current.handleSourceFailure();
  });
  expect(replacing).toBe(false);
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(1);
  // Not confirmed dead: a lease another player holds on it stays.
  expect(markPlaybackSessionDead).not.toHaveBeenCalled();
});

// The page player and the mini-player (or the VR player) can hold the same play intent at once.
const intentOptions = { sceneId: 'scene', editionId: 'e', presentationId: 'p', renditionId: 'r' };
const failOnce = async (
  hook: { current: ReturnType<typeof useCanonicalPlaybackSource> },
  position: number
) => {
  let replacing = false;
  await act(async () => {
    replacing = await hook.current.handleSourceFailure(position);
  });
  return replacing;
};

it('keeps a restart budget per consumer: one player spending its own leaves the other’s', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const page = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'page' }));
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-1'));
  const mini = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'mini' }));
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toBe('session-2'));

  expect(await failOnce(page.result, 10)).toBe(true);
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-3'));
  expect(await failOnce(page.result, 20)).toBe(true);
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-4'));
  expect(await failOnce(page.result, 30)).toBe(false);

  // The mini-player's own stall is still replaced.
  expect(await failOnce(mini.result, 40)).toBe(true);
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toBe('session-5'));
});

it('marks a confirmed dead session dead even when its player has no restarts left', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const page = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'page' }));
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-1'));
  expect(await failOnce(page.result, 10)).toBe(true);
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-2'));
  expect(await failOnce(page.result, 20)).toBe(true);
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-3'));

  // No restarts left: the failure is shown, and the dead session is still dropped from the shared
  // cache, so another player cannot pick its lease up.
  expect(await failOnce(page.result, 30)).toBe(false);
  expect(markPlaybackSessionDead).toHaveBeenCalledWith('session-3');
});

it('lets the other player follow a shared session confirmed dead, on its own budget', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  // Both players share the first session (the shared lease), then each gets its own.
  vi.mocked(acquirePlaybackSession)
    .mockImplementationOnce(() => ({
      ready: Promise.resolve(sessionPlan(1) as never),
      release: vi.fn(),
    }))
    .mockImplementationOnce(() => ({
      ready: Promise.resolve(sessionPlan(1) as never),
      release: vi.fn(),
    }))
    .mockImplementation(() => ({
      ready: Promise.resolve(sessionPlan(10 + ++created) as never),
      release: vi.fn(),
    }));
  const page = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'page' }));
  const mini = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'mini' }));
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-1'));
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toBe('session-1'));
  const fetches = vi.mocked(fetch).mock.calls.length;

  expect(await failOnce(page.result, 10)).toBe(true);
  // The mini-player follows without asking again: the session was confirmed dead.
  expect(await failOnce(mini.result, 10)).toBe(true);
  expect(vi.mocked(fetch).mock.calls.length).toBe(fetches + 1);
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toMatch(/^session-1\d$/));

  // Following spent the mini-player's budget, not the page's: the page still has one restart.
  const pageSession = page.result.current.plan?.sessionId;
  expect(await failOnce(page.result, 20)).toBe(true);
  await waitFor(() => expect(page.result.current.plan?.sessionId).not.toBe(pageSession));
  expect(await failOnce(page.result, 30)).toBe(false);
});

it('lets a paused player still holding a dead session replace it after a long time', async () => {
  // The page confirms the shared session dead; the server session is then revoked, so its master
  // answers 409 playback_failed from then on.
  let revoked = false;
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({
            error: { code: revoked ? 'playback_failed' : 'playback_restart_required' },
          }),
          { status: 409, headers: { 'Content-Type': 'application/json' } }
        )
      )
    )
  );
  let created = 0;
  vi.mocked(acquirePlaybackSession)
    .mockImplementationOnce(() => ({
      ready: Promise.resolve(sessionPlan(1) as never),
      release: vi.fn(),
    }))
    .mockImplementationOnce(() => ({
      ready: Promise.resolve(sessionPlan(1) as never),
      release: vi.fn(),
    }))
    .mockImplementation(() => ({
      ready: Promise.resolve(sessionPlan(10 + ++created) as never),
      release: vi.fn(),
    }));
  const page = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'page' }));
  const mini = renderHook(() => useCanonicalPlaybackSource({ ...intentOptions, consumer: 'mini' }));
  await waitFor(() => expect(page.result.current.plan?.sessionId).toBe('session-1'));
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toBe('session-1'));
  expect(await failOnce(page.result, 10)).toBe(true);
  revoked = true;

  // The mini-player stays paused for an hour while many other sessions end.
  const later = Date.now() + 60 * 60_000;
  const now = vi.spyOn(Date, 'now').mockReturnValue(later);
  for (let index = 0; index < 100; index += 1) {
    recordPlaybackSessionRestartRequired(`other-${index}`, later);
  }
  try {
    expect(await failOnce(mini.result, 10)).toBe(true);
  } finally {
    now.mockRestore();
  }
  await waitFor(() => expect(mini.result.current.plan?.sessionId).toMatch(/^session-1\d$/));
});

it('starts a new session when the prepared one must restart (its GPU stalled)', async () => {
  vi.mocked(acquirePlaybackSession)
    .mockReturnValueOnce({
      ready: Promise.reject(new PlaybackRestartRequiredError()),
      release: vi.fn(),
    })
    .mockReturnValueOnce({ ready: Promise.resolve(plan as never), release: vi.fn() });
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({
      sceneId: 'scene',
      editionId: 'e',
      presentationId: 'p',
      renditionId: 'r',
    })
  );
  await waitFor(() => expect(result.current.plan).toEqual(plan));
  expect(result.current.failed).toBe(false);
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(2);
});

it('gives up after two automatic restarts and shows the failure', async () => {
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.reject(new PlaybackRestartRequiredError()),
    release: vi.fn(),
  }));
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({
      sceneId: 'scene',
      editionId: 'e',
      presentationId: 'p',
      renditionId: 'r',
    })
  );
  await waitFor(() => expect(result.current.failed).toBe(true));
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(3);
});

it('does not retry a plain preparation failure on its own', async () => {
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.reject(new Error('playback_unavailable')),
    release: vi.fn(),
  }));
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({
      sceneId: 'scene',
      editionId: 'e',
      presentationId: 'p',
      renditionId: 'r',
    })
  );
  await waitFor(() => expect(result.current.failed).toBe(true));
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(1);
});

const requestedStart = (call: number) =>
  (vi.mocked(acquirePlaybackSession).mock.calls[call]?.[1] as { startPositionMs?: number })
    ?.startPositionMs;

it('starts a transcode at the resume position, and a replacement where the stream failed', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({ sceneId: 'scene', editionId: 'e', startPosition: 120 })
  );
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-1'));
  expect(requestedStart(0)).toBe(120_000);

  // The GPU stalls at 30:00: the replacement starts at 30:00, not 0 and not the resume point.
  await act(async () => {
    await result.current.handleSourceFailure(1800);
  });
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-2'));
  expect(requestedStart(1)).toBe(1_800_000);
  expect(result.current.startPosition).toBe(1800);
  expect(markPlaybackSessionDead).toHaveBeenCalledWith('session-1');

  // A seek before the stream's start asks for a session there, outside the restart budget.
  act(() => result.current.restartAt(600));
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-3'));
  expect(requestedStart(2)).toBe(600_000);
});

it('keeps the last requested start when the viewer presses Try again', async () => {
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const { result } = renderHook(() =>
    useCanonicalPlaybackSource({ sceneId: 'scene', editionId: 'e', startPosition: 120 })
  );
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-1'));
  act(() => result.current.restartAt(600));
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-2'));

  // The session at 600 s fails and the viewer retries: it starts at 600 s again, not at 120 s.
  act(() => result.current.retry());
  await waitFor(() => expect(result.current.plan?.sessionId).toBe('session-3'));
  expect(requestedStart(2)).toBe(600_000);
  expect(result.current.startPosition).toBe(600);
});

it('keeps the restart budget across a remount of the same player (route change)', async () => {
  vi.stubGlobal('fetch', restartRequiredFetch());
  let created = 0;
  vi.mocked(acquirePlaybackSession).mockImplementation(() => ({
    ready: Promise.resolve(sessionPlan(++created) as never),
    release: vi.fn(),
  }));
  const options = { sceneId: 'scene', editionId: 'e', presentationId: 'p', renditionId: 'r' };
  const first = renderHook(() => useCanonicalPlaybackSource(options));
  await waitFor(() => expect(first.result.current.plan?.sessionId).toBe('session-1'));
  await act(async () => {
    await first.result.current.handleSourceFailure(10);
  });
  await waitFor(() => expect(first.result.current.plan?.sessionId).toBe('session-2'));
  first.unmount();

  const second = renderHook(() => useCanonicalPlaybackSource(options));
  await waitFor(() => expect(second.result.current.plan?.sessionId).toBe('session-3'));
  await act(async () => {
    await second.result.current.handleSourceFailure(20);
  });
  await waitFor(() => expect(second.result.current.plan?.sessionId).toBe('session-4'));
  let third = true;
  await act(async () => {
    third = await second.result.current.handleSourceFailure(30);
  });
  expect(third).toBe(false);
  expect(acquirePlaybackSession).toHaveBeenCalledTimes(4);
});
