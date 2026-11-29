import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import LibraryScanAdmin from '../LibraryScanAdmin';
import { ACTIVE_SCAN_POLL_INTERVAL_MS } from '../../../../platform/admin/polling';

const library = {
  id: 'library-1',
  name: 'Main Collection',
  createdAt: '2026-08-10T12:00:00Z',
  updatedAt: '2026-08-10T12:00:00Z',
};

const sources = [
  {
    id: 'source-1',
    libraryId: library.id,
    name: 'Primary NAS',
    kind: 'filesystem' as const,
    locator: '/media/main',
    enabled: true,
    createdAt: '2026-08-10T12:00:00Z',
    updatedAt: '2026-08-10T12:00:00Z',
  },
  {
    id: 'source-2',
    libraryId: library.id,
    name: 'Offline archive',
    kind: 'filesystem' as const,
    locator: '/media/archive',
    enabled: true,
    createdAt: '2026-08-10T12:00:00Z',
    updatedAt: '2026-08-10T12:00:00Z',
  },
];

const runningScan = {
  id: 'scan-1',
  libraryId: library.id,
  status: 'running',
  phase: 'discovering',
  observedFiles: 12,
  hashedFiles: 7,
  unchangedFiles: 4,
  missingFiles: 0,
  failedFiles: 1,
  bytesHashed: 8192,
  sourceErrors: [
    { sourceId: 'source-2', code: 'source_unavailable', message: 'Source is unavailable.' },
  ],
  startedAt: '2026-08-10T12:00:00Z',
  completedAt: null,
  createdAt: '2026-08-10T12:00:00Z',
  updatedAt: '2026-08-10T12:00:02Z',
};

const renderScanAdmin = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <LibraryScanAdmin library={library} sources={sources} />
    </QueryClientProvider>
  );
};

describe('LibraryScanAdmin', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('labels a scoped scan with its location rather than all library sources', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(
        async () =>
          new Response(
            JSON.stringify({
              items: [{ ...runningScan, sourceId: 'source-1' }],
              nextCursor: null,
            })
          )
      )
    );
    renderScanAdmin();
    expect(await screen.findByText('Discovering files in Primary NAS')).toBeTruthy();
    expect(screen.getByText('Location: Primary NAS — /media/main')).toBeTruthy();
    expect(screen.queryByText(/2 enabled locations/)).toBeNull();
  });

  it('leaves scan initiation in the persistent administration action bar', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );

    renderScanAdmin();
    expect(await screen.findByText('No scans yet.')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Scan library' })).toBeNull();
  });

  it('updates active progress and preserves understandable partial source failures', async () => {
    vi.useFakeTimers();
    const completed = {
      ...runningScan,
      status: 'completed',
      phase: 'complete',
      observedFiles: 20,
      hashedFiles: 10,
      unchangedFiles: 9,
      missingFiles: 2,
      completedAt: '2026-08-10T12:00:05Z',
      updatedAt: '2026-08-10T12:00:05Z',
    };
    let requests = 0;
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        requests += 1;
        return new Response(
          JSON.stringify({ items: requests === 1 ? [runningScan] : [completed], nextCursor: null })
        );
      })
    );

    renderScanAdmin();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(screen.getByText('Discovering files in Main Collection')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'View scan issues' }));
    expect(screen.getByRole('dialog', { name: 'Scan issues' })).toBeTruthy();
    expect(screen.getByText('Offline archive')).toBeTruthy();
    expect(screen.getByText('Source is unavailable.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Close scan issues' }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_INTERVAL_MS + 1);
    });
    expect(screen.getByText('Main Collection scan completed')).toBeTruthy();
    expect(screen.getByText('Files found')).toBeTruthy();
    expect(screen.getByText('Inventory checked')).toBeTruthy();
    expect(screen.getByText('Newly verified')).toBeTruthy();
    expect(screen.getByText('Changed')).toBeTruthy();
    expect(screen.getByText('Other rechecks')).toBeTruthy();
    expect(screen.getByText('Already current')).toBeTruthy();
    expect(screen.getByText('Remaining')).toBeTruthy();
    expect(screen.getByText('Metadata matching')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'View matching activity' })).toHaveAttribute(
      'href',
      '#operational-jobs'
    );
    expect(screen.queryByText('Missing')).toBeNull();
    expect(screen.queryByText('Failed')).toBeNull();
    expect(screen.getByRole('button', { name: 'View scan issues' })).toHaveTextContent(
      '2 previously indexed files were not found.'
    );
    expect(screen.getByRole('button', { name: 'View scan issues' })).toHaveTextContent(
      '1 file could not be checked.'
    );
    expect(screen.getByText('20')).toBeTruthy();
    expect(screen.getByText('19')).toBeTruthy();
    expect(screen.getByText('5s')).toBeTruthy();
  });

  it('requires inline confirmation before cancelling an active scan', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      if (request.method === 'DELETE') {
        return new Response(JSON.stringify({ ...runningScan, status: 'cancelling' }), {
          status: 202,
        });
      }
      return new Response(JSON.stringify({ items: [runningScan], nextCursor: null }));
    });
    vi.stubGlobal('fetch', fetchMock);

    renderScanAdmin();
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel scan' }));
    expect(screen.getByText('Stop this scan after the current work settles?')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Confirm cancellation' }));

    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([request]) => request instanceof Request && request.method === 'DELETE'
        )
      ).toBe(true)
    );
    expect(await screen.findByText('Cancelling Main Collection scan')).toBeTruthy();
  });
});
