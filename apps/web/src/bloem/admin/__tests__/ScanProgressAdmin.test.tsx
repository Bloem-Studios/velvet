import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { ScanJob } from '../../../platform/admin/libraryScansApi';
import ScanProgressAdmin, { IDLE_SCAN_POLL_MS } from '../ScanProgressAdmin';

const mocks = vi.hoisted(() => ({
  listLibraryScans: vi.fn(),
  listVelvetLibraries: vi.fn(),
}));

vi.mock('../../../platform/admin/libraryScansApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../platform/admin/libraryScansApi')>()),
  listLibraryScans: mocks.listLibraryScans,
}));
vi.mock('../../../platform/velvet/canonicalScenesSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../platform/velvet/canonicalScenesSdk')>()),
  listVelvetLibraries: mocks.listVelvetLibraries,
}));

const scan = (overrides: Partial<ScanJob> = {}): ScanJob => ({
  id: 'scan-1',
  libraryId: 'lib-1',
  status: 'running',
  phase: 'verifying',
  observedFiles: 1000,
  hashedFiles: 300,
  unchangedFiles: 100,
  missingFiles: 0,
  failedFiles: 0,
  bytesHashed: 2.5e12,
  sourceErrors: [],
  startedAt: new Date(Date.now() - 65_000).toISOString(),
  completedAt: null,
  createdAt: new Date(Date.now() - 70_000).toISOString(),
  updatedAt: new Date().toISOString(),
  ...overrides,
});

const serveScans = (byLibrary: Record<string, ScanJob[]>) => {
  mocks.listVelvetLibraries.mockResolvedValue(
    Object.keys(byLibrary).map((id) => ({ id, name: `Library ${id}` }))
  );
  mocks.listLibraryScans.mockImplementation(async (id: string) => byLibrary[id] ?? []);
};

let client: QueryClient;
const renderPage = () => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ScanProgressAdmin />
    </QueryClientProvider>
  );
};

beforeEach(() => {
  mocks.listLibraryScans.mockReset();
  mocks.listVelvetLibraries.mockReset();
});
afterEach(() => {
  vi.restoreAllMocks();
});

describe('ScanProgressAdmin', () => {
  it('test_scan_progress_lists_every_library_with_phase_files_tb_rate', async () => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1_000_000);
    serveScans({
      a: [
        scan({ id: 'a-new', libraryId: 'a' }),
        scan({ id: 'a-old', libraryId: 'a', hashedFiles: 1 }),
      ],
      b: [scan({ id: 'b-1', libraryId: 'b', bytesHashed: 1.2e12, hashedFiles: 7 })],
    });
    renderPage();
    const a = within(await screen.findByRole('article', { name: /Library a/ }));
    const b = within(screen.getByRole('article', { name: /Library b/ }));
    expect(a.getByText('Verifying')).toBeInTheDocument();
    expect(a.getByText('2.50 TB')).toBeInTheDocument();
    expect(a.getByText('1,000')).toBeInTheDocument();
    expect(a.getByText('300')).toBeInTheDocument();
    expect(b.getByText('1.20 TB')).toBeInTheDocument();
    expect(a.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40');
    // Digits in the browser's locale (en-US under jsdom); units through Lingui.
    expect(a.getByText('400 / 1,000 · 40%')).toBeInTheDocument();
    // No rate yet: one sample.
    expect(a.getByText('Estimating…')).toBeInTheDocument();

    // A second poll 10 s later, 11.4 GB and 50 files further on.
    now.mockReturnValue(1_010_000);
    serveScans({
      a: [scan({ id: 'a-new', libraryId: 'a', bytesHashed: 2.5e12 + 11.4e9, hashedFiles: 350 })],
      b: [scan({ id: 'b-1', libraryId: 'b' })],
    });
    await act(async () => {
      await client.invalidateQueries();
    });
    const a2 = within(await screen.findByRole('article', { name: /Library a/ }));
    expect(await a2.findByText('1.14 GB/s')).toBeInTheDocument();
    expect(a2.getByText('5.0 files/s')).toBeInTheDocument();
    // 550 remaining at 5 files/s.
    expect(a2.getByText('1m 50s')).toBeInTheDocument();
  });

  it('test_counting_files_label_while_discovering', async () => {
    serveScans({
      a: [
        scan({
          libraryId: 'a',
          phase: 'discovering',
          observedFiles: 12,
          hashedFiles: 0,
          unchangedFiles: 0,
        }),
      ],
    });
    renderPage();
    const card = within(await screen.findByRole('article', { name: /Library a/ }));
    expect(card.getByText('Counting files…')).toBeInTheDocument();
    expect(card.queryByRole('progressbar')).toBeNull();
  });

  it('test_completed_and_cancelled_states', async () => {
    serveScans({
      done: [
        scan({
          libraryId: 'done',
          status: 'completed',
          phase: 'complete',
          completedAt: new Date().toISOString(),
        }),
      ],
      stopped: [scan({ libraryId: 'stopped', status: 'cancelled', phase: 'verifying' })],
      broken: [
        scan({
          libraryId: 'broken',
          status: 'failed',
          phase: 'verifying',
          error: 'disk went away',
        }),
      ],
      waiting: [scan({ libraryId: 'waiting', status: 'queued', phase: 'queued' })],
      never: [],
    });
    renderPage();
    const done = within(await screen.findByRole('article', { name: /Library done/ }));
    expect(done.getByText('Completed')).toBeInTheDocument();
    expect(done.queryByText('Counting files…')).toBeNull();
    expect(done.queryByText('Estimating…')).toBeNull();
    const stopped = within(screen.getByRole('article', { name: /Library stopped/ }));
    expect(stopped.getByText('Cancelled')).toBeInTheDocument();
    expect(stopped.queryByText('Estimating…')).toBeNull();
    const broken = within(screen.getByRole('article', { name: /Library broken/ }));
    expect(broken.getByText('Failed')).toBeInTheDocument();
    expect(broken.getByText('disk went away')).toBeInTheDocument();
    const waiting = within(screen.getByRole('article', { name: /Library waiting/ }));
    expect(waiting.getByText('Queued')).toBeInTheDocument();
    expect(waiting.queryByRole('progressbar')).toBeNull();
    const never = within(screen.getByRole('article', { name: /Library never/ }));
    expect(never.getByText('No scans yet')).toBeInTheDocument();
  });

  it('test_scan_progress_polls_only_while_active', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      serveScans({
        busy: [scan({ id: 'busy-1', libraryId: 'busy' })],
        idle: [
          scan({
            id: 'idle-1',
            libraryId: 'idle',
            status: 'completed',
            phase: 'complete',
            completedAt: new Date().toISOString(),
          }),
        ],
      });
      renderPage();
      await screen.findByRole('article', { name: /Library idle/ });
      await within(screen.getByRole('article', { name: /Library busy/ })).findByText('Verifying');
      const reads = (id: string) =>
        mocks.listLibraryScans.mock.calls.filter(([libraryId]) => libraryId === id).length;
      const busyBefore = reads('busy');
      const idleBefore = reads('idle');

      // Thirty seconds: the active library polls every 10 s (not upstream's 2.5 s); the idle one not at all.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(30_000);
      });
      expect(reads('busy') - busyBefore).toBeGreaterThanOrEqual(2);
      expect(reads('busy') - busyBefore).toBeLessThanOrEqual(4);
      expect(reads('idle')).toBe(idleBefore);

      // The idle library is read again once a minute, so a newly started scan still shows up.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(IDLE_SCAN_POLL_MS);
      });
      expect(reads('idle') - idleBefore).toBe(1);
    } finally {
      vi.useRealTimers();
    }
  });
});
