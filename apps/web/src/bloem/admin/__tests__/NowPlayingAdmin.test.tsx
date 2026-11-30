import React from 'react';
import { QueryClient, QueryClientProvider, focusManager } from '@tanstack/react-query';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import type { BloemLiveSession } from '../../../platform/velvet/generated';
import NowPlayingAdmin from '../NowPlayingAdmin';

const LIVE_PATH = '/api/v1/bloem/admin/activity/live';

const session = (overrides: Partial<BloemLiveSession> = {}): BloemLiveSession => ({
  sessionId: 'session-1',
  accountDigest: 'abcdef0123456789abcdef',
  displayName: 'Anna Visser',
  email: 'anna@example.test',
  libraryId: 'library-1',
  libraryName: 'Films',
  sceneId: 'scene-1',
  sceneTitle: 'The Long Walk',
  kind: 'progress',
  intent: 'transcode',
  executor: 'qsv',
  executorDevice: '/dev/dri/renderD128',
  clientIp: '203.0.113.7',
  deviceLabel: 'Firefox on Linux',
  positionMs: 1_500_000,
  durationMs: 6_000_000,
  width: 1920,
  height: 1080,
  bitrate: 8_400_000,
  startedAt: new Date(Date.now() - 12 * 60_000).toISOString(),
  lastActivityAt: new Date().toISOString(),
  ...overrides,
});

type Handler = (request: Request, path: string) => Response | Promise<Response>;
const serve = (handler: Handler) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    return handler(request, new URL(request.url).pathname);
  });
const json = (body: unknown) => new Response(JSON.stringify(body));

const renderPage = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <TanStackRouterTestProvider initialEntries={['/admin']}>
        <NowPlayingAdmin />
      </TanStackRouterTestProvider>
    </QueryClientProvider>
  );

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('NowPlayingAdmin', () => {
  it('test_now_playing_lists_live_sessions_with_name_title_progress_delivery_ip_device', async () => {
    serve(() => json({ items: [session()] }));
    renderPage();
    const card = within(await screen.findByRole('article', { name: /Anna Visser/ }));
    expect(card.getByRole('link', { name: 'The Long Walk' })).toHaveAttribute(
      'href',
      '/scene/scene-1'
    );
    expect(card.getByText('Films')).toBeInTheDocument();
    expect(card.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '25');
    expect(card.getByText('25m / 1h 40m')).toBeInTheDocument();
    expect(card.getByText('Transcode · QSV')).toBeInTheDocument();
    expect(card.getByText('1080p')).toBeInTheDocument();
    expect(card.getByText('8.4 Mbps')).toBeInTheDocument();
    expect(card.getByText('203.0.113.7')).toBeInTheDocument();
    expect(card.getByText('Firefox on Linux')).toBeInTheDocument();
    expect(card.getByText('started 12 min ago')).toBeInTheDocument();
  });

  it('test_now_playing_polls_every_5_seconds', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'],
    });
    const fetchSpy = serve(() => json({ items: [session()] }));
    const advance = (ms: number) =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    const liveCalls = () =>
      fetchSpy.mock.calls.filter(([input]) =>
        new URL((input as Request).url).pathname.endsWith(LIVE_PATH)
      ).length;
    renderPage();
    await advance(10);
    expect(liveCalls()).toBe(1);
    await advance(4_900);
    expect(liveCalls()).toBe(1);
    await advance(200);
    expect(liveCalls()).toBe(2);
    await advance(5_000);
    expect(liveCalls()).toBe(3);

    // A hidden page does not poll.
    act(() => focusManager.setFocused(false));
    try {
      await advance(15_000);
      expect(liveCalls()).toBe(3);
    } finally {
      act(() => focusManager.setFocused(undefined));
    }
  });

  it('test_stop_asks_then_calls_delete_and_refetches', async () => {
    let live: BloemLiveSession[] = [session()];
    const deletes: string[] = [];
    serve((request, path) => {
      if (request.method === 'DELETE') {
        deletes.push(path);
        live = [];
        return new Response(null, { status: 204 });
      }
      return json({ items: live });
    });
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValue(true);
    renderPage();
    const stop = await screen.findByRole('button', { name: 'Stop Anna Visser’s stream' });

    await userEvent.click(stop);
    expect(confirm).toHaveBeenCalledWith('Stop this stream? The viewer can restart it.');
    expect(deletes).toEqual([]);

    await userEvent.click(stop);
    await waitFor(() => expect(deletes).toEqual([`${LIVE_PATH}/session-1`]));
    expect(await screen.findByText('Nobody is watching right now.')).toBeInTheDocument();
  });

  it('test_now_playing_empty_state', async () => {
    serve(() => json({ items: [] }));
    renderPage();
    expect(await screen.findByText('Nobody is watching right now.')).toBeInTheDocument();
    expect(screen.queryByRole('article')).toBeNull();
  });

  it('test_unknown_person_shows_digest_prefix', async () => {
    serve(() =>
      json({
        items: [
          session({ displayName: '', email: '' }),
          session({ sessionId: 'session-2', displayName: '', email: 'bob@example.test' }),
        ],
      })
    );
    renderPage();
    expect(await screen.findByRole('article', { name: /Unknown \(abcdef01\)/ })).toBeVisible();
    expect(screen.getByRole('article', { name: /bob@example\.test/ })).toBeVisible();
  });
});
