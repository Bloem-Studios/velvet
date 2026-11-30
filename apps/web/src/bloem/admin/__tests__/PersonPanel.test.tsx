import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import type {
  BloemActivityPerson,
  BloemLiveSession,
  BloemPlayHistoryEntry,
} from '../../../platform/velvet/generated';
import NowPlayingAdmin from '../NowPlayingAdmin';
import PersonPanel from '../PersonPanel';
import PlayHistoryAdmin from '../PlayHistoryAdmin';
import { closePersonPanel, openPersonPanel } from '../personPanelStore';

const DIGEST = 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789';
const PERSON_PATH = `/api/v1/bloem/admin/activity/accounts/${DIGEST}`;

const live = (overrides: Partial<BloemLiveSession> = {}): BloemLiveSession => ({
  sessionId: 'session-1',
  accountDigest: DIGEST,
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

const entry = (overrides: Partial<BloemPlayHistoryEntry> = {}): BloemPlayHistoryEntry => ({
  id: 'viewing-1',
  accountDigest: DIGEST,
  displayName: 'Anna Visser',
  email: 'anna@example.test',
  libraryId: 'library-1',
  libraryName: 'Films',
  sceneId: 'scene-9',
  sceneTitle: 'Earlier Film',
  intent: 'direct',
  executor: '',
  executorDevice: '',
  clientIp: '203.0.113.7',
  deviceLabel: 'Safari on iOS',
  startedAt: '2026-11-29T20:00:00Z',
  lastActivityAt: '2026-11-29T21:30:00Z',
  endedAt: null,
  watchedMs: 5_400_000,
  furthestPositionMs: 5_700_000,
  durationMs: 6_000_000,
  completed: true,
  width: 1920,
  height: 1080,
  bitrate: 8_000_000,
  sessionCount: 3,
  ...overrides,
});

const person = (overrides: Partial<BloemActivityPerson> = {}): BloemActivityPerson => ({
  accountDigest: DIGEST,
  displayName: 'Anna Visser',
  email: 'anna@example.test',
  plays: 42,
  watchedMs: 7_200_000,
  completionRate: 0.75,
  firstPlayedAt: '2026-10-01T10:00:00Z',
  lastPlayedAt: '2026-11-29T21:30:00Z',
  live: [live()],
  recent: [entry()],
  devices: [
    {
      label: 'Safari on iOS',
      plays: 30,
      firstSeen: '2026-10-01T10:00:00Z',
      lastSeen: '2026-11-29T21:30:00Z',
    },
  ],
  addresses: [
    {
      ip: '198.51.100.9',
      plays: 12,
      firstSeen: '2026-10-02T10:00:00Z',
      lastSeen: '2026-11-28T21:30:00Z',
    },
  ],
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
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const wrap = (children: React.ReactNode) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <TanStackRouterTestProvider initialEntries={['/admin']}>{children}</TanStackRouterTestProvider>
  </QueryClientProvider>
);

afterEach(() => {
  act(() => closePersonPanel());
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('PersonPanel', () => {
  it('test_person_panel_shows_totals_live_recent_devices_ips', async () => {
    serve((_, path) => (path === PERSON_PATH ? json(person()) : json({}, 404)));
    render(wrap(<PersonPanel />));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    act(() => openPersonPanel(DIGEST));

    const dialog = within(await screen.findByRole('dialog', { name: 'Anna Visser' }));
    expect(await dialog.findByText('anna@example.test')).toBeInTheDocument();
    const totals = within(dialog.getByRole('region', { name: 'Totals' }));
    expect(totals.getByText('42')).toBeInTheDocument();
    expect(totals.getByText('2h 00m')).toBeInTheDocument();
    expect(totals.getByText('75%')).toBeInTheDocument();

    const nowPlaying = within(dialog.getByRole('region', { name: 'Watching now' }));
    expect(nowPlaying.getByText('The Long Walk')).toBeInTheDocument();
    expect(nowPlaying.getByText('25m / 1h 40m')).toBeInTheDocument();
    expect(nowPlaying.getByText('Transcode · QSV')).toBeInTheDocument();
    expect(nowPlaying.getByText('Firefox on Linux')).toBeInTheDocument();

    const recent = within(dialog.getByRole('region', { name: 'Recent viewings' }));
    expect(recent.getByText('Earlier Film')).toBeInTheDocument();

    const devices = within(dialog.getByRole('region', { name: 'Devices' }));
    expect(devices.getByText('Safari on iOS')).toBeInTheDocument();
    expect(devices.getByText(/30 plays/)).toBeInTheDocument();
    const addresses = within(dialog.getByRole('region', { name: 'IP addresses' }));
    expect(addresses.getByText('198.51.100.9')).toBeInTheDocument();
    expect(addresses.getByText(/12 plays/)).toBeInTheDocument();
  });

  it('test_clicking_person_in_now_playing_and_history_opens_panel', async () => {
    serve((_, path) => {
      if (path === '/api/v1/bloem/admin/activity/live') return json({ items: [live()] });
      if (path === '/api/v1/bloem/admin/activity/history')
        return json({ items: [entry()], nextCursor: null });
      if (path === '/api/v1/bloem/admin/activity/accounts') return json({ items: [] });
      if (path === PERSON_PATH) return json(person());
      return json({ items: [] });
    });
    const nowPlaying = render(wrap(<NowPlayingAdmin />));
    const card = within(await screen.findByRole('article', { name: /Anna Visser/ }));
    await userEvent.click(card.getByRole('button', { name: 'Anna Visser' }));
    expect(await screen.findByRole('dialog', { name: 'Anna Visser' })).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    nowPlaying.unmount();

    render(wrap(<PlayHistoryAdmin />));
    const row = within((await screen.findByText('Earlier Film')).closest('tr')!);
    await userEvent.click(row.getByRole('button', { name: 'Anna Visser' }));
    expect(await screen.findByRole('dialog', { name: 'Anna Visser' })).toBeInTheDocument();
    // The name button does not also expand the row.
    expect(screen.queryByRole('region', { name: 'Viewing details' })).not.toBeInTheDocument();
  });

  it('test_person_panel_for_unprofiled_account', async () => {
    serve(() =>
      json(person({ displayName: '', email: '', live: [], recent: [], devices: [], addresses: [] }))
    );
    render(wrap(<PersonPanel />));
    act(() => openPersonPanel(DIGEST));
    expect(await screen.findByRole('dialog', { name: 'Unknown (abcdef01)' })).toBeInTheDocument();
    expect(await screen.findByText('42')).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Watching now' })).not.toBeInTheDocument();
  });

  it('test_person_panel_closes_with_escape_and_button', async () => {
    serve(() => json(person()));
    render(wrap(<PersonPanel />));
    act(() => openPersonPanel(DIGEST));
    await screen.findByRole('dialog', { name: 'Anna Visser' });
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    act(() => openPersonPanel(DIGEST));
    await screen.findByRole('dialog', { name: 'Anna Visser' });
    await userEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('test_person_panel_404_message', async () => {
    serve(() => json({ code: 'person_not_found', message: 'not found' }, 404));
    render(wrap(<PersonPanel />));
    act(() => openPersonPanel(DIGEST));
    expect(await screen.findByText('No activity for this person')).toBeInTheDocument();
  });

  it('shows a retry message on other errors and polls every 10 s while open', async () => {
    let calls = 0;
    serve(() => {
      calls += 1;
      return calls === 1 ? json({ code: 'internal', message: 'x' }, 500) : json(person());
    });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    render(wrap(<PersonPanel />));
    act(() => openPersonPanel(DIGEST));
    expect(await screen.findByText(/Couldn’t load this person/)).toBeInTheDocument();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_500);
    });
    expect(await screen.findByRole('dialog', { name: 'Anna Visser' })).toBeInTheDocument();
    expect(calls).toBe(2);
  });
});
