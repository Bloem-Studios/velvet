import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { BloemPlayHistoryEntry } from '../../../platform/velvet/generated';
import PlayHistoryAdmin from '../PlayHistoryAdmin';

const HISTORY_PATH = '/api/v1/bloem/admin/activity/history';

const entry = (overrides: Partial<BloemPlayHistoryEntry> = {}): BloemPlayHistoryEntry => ({
  id: 'viewing-1',
  accountDigest: 'abcdef0123456789',
  displayName: 'Anna Visser',
  email: 'anna@example.test',
  libraryId: 'library-1',
  libraryName: 'Films',
  sceneId: 'scene-1',
  sceneTitle: 'The Long Walk',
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

const serve = (handler: (request: Request, path: string) => Response | Promise<Response>) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    return handler(request, new URL(request.url).pathname);
  });
const json = (body: unknown) => new Response(JSON.stringify(body));

// The history requests' query strings, in order.
const serveHistory = (pages: (cursor: string | null) => unknown) => {
  const requests: URLSearchParams[] = [];
  serve((request, path) => {
    const url = new URL(request.url);
    if (path === HISTORY_PATH) {
      requests.push(url.searchParams);
      return json(pages(url.searchParams.get('cursor')));
    }
    if (path === '/api/v1/bloem/admin/activity/accounts')
      return json({
        items: [
          {
            accountDigest: 'abcdef0123456789',
            displayName: 'Anna Visser',
            email: '',
            lastPlayedAt: null,
          },
          { accountDigest: 'fedcba9876543210', displayName: '', email: '', lastPlayedAt: null },
        ],
      });
    if (path === '/api/v1/libraries')
      return json({
        items: [
          { id: 'library-1', name: 'Films', createdAt: '', updatedAt: '' },
          { id: 'library-2', name: 'Series', createdAt: '', updatedAt: '' },
        ],
        nextCursor: null,
      });
    return new Response(JSON.stringify({ code: 'not_found', message: path }), { status: 404 });
  });
  return requests;
};

const renderPage = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PlayHistoryAdmin />
    </QueryClientProvider>
  );

const localMidnight = (year: number, monthIndex: number, day: number) =>
  new Date(year, monthIndex, day).toISOString();

afterEach(() => vi.restoreAllMocks());

describe('PlayHistoryAdmin', () => {
  it('test_history_filters_reach_request', async () => {
    const requests = serveHistory(() => ({ items: [entry()], nextCursor: null }));
    renderPage();
    expect(await screen.findByText('The Long Walk')).toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect([...requests[0].keys()].filter((key) => key !== 'limit')).toEqual([]);

    const person = screen.getByLabelText('Person');
    await within(person).findByRole('option', { name: 'Unknown (fedcba98)' });
    await userEvent.selectOptions(person, 'fedcba9876543210');
    await within(screen.getByLabelText('Library')).findByRole('option', { name: 'Series' });
    await userEvent.selectOptions(screen.getByLabelText('Library'), 'library-2');
    await userEvent.selectOptions(screen.getByLabelText('Completed'), 'false');
    await userEvent.selectOptions(screen.getByLabelText('Delivery'), 'transcode');
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-11-01' } });
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-11-30' } });
    await userEvent.type(screen.getByLabelText('Title'), 'walk');

    await waitFor(() => expect(requests.at(-1)?.get('q')).toBe('walk'));
    const last = requests.at(-1)!;
    expect(last.get('accountDigest')).toBe('fedcba9876543210');
    expect(last.get('libraryId')).toBe('library-2');
    expect(last.get('completed')).toBe('false');
    expect(last.get('intent')).toBe('transcode');
    // Local midnight of the first day, and local midnight after the last day (to is exclusive).
    expect(last.get('from')).toBe(localMidnight(2026, 10, 1));
    expect(last.get('to')).toBe(localMidnight(2026, 11, 1));
    // The title search waits for typing to pause: no request carries a partial word.
    expect(requests.some((params) => ['w', 'wa', 'wal'].includes(params.get('q') ?? ''))).toBe(
      false
    );
  });

  it('test_history_load_more_uses_cursor', async () => {
    const requests = serveHistory((cursor) =>
      cursor === 'page-2'
        ? { items: [entry({ id: 'viewing-2', sceneTitle: 'Second Page' })], nextCursor: null }
        : { items: [entry()], nextCursor: 'page-2' }
    );
    renderPage();
    expect(await screen.findByText('The Long Walk')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
    expect(await screen.findByText('Second Page')).toBeInTheDocument();
    expect(requests.map((params) => params.get('cursor'))).toEqual([null, 'page-2']);
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
  });

  it('shows a viewing with its watched time, progress and delivery, and expands its details', async () => {
    serveHistory(() => ({ items: [entry()], nextCursor: null }));
    renderPage();
    const row = within((await screen.findByText('The Long Walk')).closest('tr')!);
    expect(row.getByText('Anna Visser')).toBeInTheDocument();
    expect(row.getByText('1h 30m')).toBeInTheDocument();
    expect(row.getByText('95%')).toBeInTheDocument();
    expect(row.getByText('Completed')).toBeInTheDocument();
    expect(row.getByText('Direct')).toBeInTheDocument();
    const toggle = row.getByRole('button', { expanded: false });
    await userEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const details = within(screen.getByRole('region', { name: 'Viewing details' }));
    expect(details.getByText('3')).toBeInTheDocument();
    expect(details.getByText('1080p')).toBeInTheDocument();
    expect(details.getByText('8.0 Mbps')).toBeInTheDocument();
  });
});
