import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import JobOperationsAdmin from '../JobOperationsAdmin';

vi.mock('../../../../platform/admin/metadataApi', () => ({
  listMetadataProviders: vi.fn(async () => [{ id: 'provider-1', name: 'Catalog provider' }]),
}));

const job = {
  id: 'job-1',
  libraryId: 'library-1',
  type: 'synthetic_media',
  idempotencyKey: 'request-1',
  parentJobId: '',
  status: 'succeeded',
  progress: { current: 2, total: 2, unit: 'steps' },
  attempt: 1,
  maxAttempts: 3,
  cancellationRequestedAt: null,
  result: { synthetic: true },
  error: { code: '', message: '' },
  startedAt: '2026-08-10T12:00:00Z',
  completedAt: '2026-08-10T12:00:01Z',
  createdAt: '2026-08-10T12:00:00Z',
  updatedAt: '2026-08-10T12:00:01Z',
  subtasks: [
    {
      id: 'subtask-1',
      key: 'analyze',
      label: 'Analyze synthetic media',
      status: 'succeeded',
      progress: { current: 1, total: 1, unit: 'steps' },
      error: { code: '', message: '' },
      createdAt: '2026-08-10T12:00:00Z',
      updatedAt: '2026-08-10T12:00:01Z',
    },
  ],
};

const generatedMediaJob = {
  ...job,
  id: 'job-2',
  type: 'generated_asset',
  assetType: 'perceptual_fingerprint',
  deferralReason: 'Background work deferred: memory stall time 25.0%.',
  idempotencyKey: 'request-2',
  progress: { current: 1, total: 1, unit: 'asset' },
  result: null,
  subtasks: [],
};

describe('JobOperationsAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('shows background work in plain language without exposing test controls', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(request.url).pathname + new URL(request.url).search;
      if (url.startsWith('/api/v1/libraries?')) {
        return new Response(
          JSON.stringify({
            items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
            nextCursor: null,
          })
        );
      }
      if (url.includes('/jobs/job-1/events')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'event-1',
                jobId: job.id,
                sequence: 4,
                type: 'succeeded',
                status: 'succeeded',
                progress: job.progress,
                detail: { steps: 2 },
                createdAt: job.completedAt,
              },
            ],
            nextAfter: 4,
            hasMore: false,
          })
        );
      }
      if (url.endsWith('/jobs/job-1')) return new Response(JSON.stringify(job));
      return new Response(JSON.stringify({ items: [job, generatedMediaJob], nextCursor: null }));
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <JobOperationsAdmin />
      </QueryClientProvider>
    );

    expect(await screen.findByRole('heading', { name: 'Synthetic media check' })).toBeTruthy();
    expect(
      await screen.findByText('Background work deferred: memory stall time 25.0%.')
    ).toBeTruthy();
    expect(screen.getByText('Analyze synthetic media')).toBeTruthy();
    const technicalDetails = screen.getByText('Technical details').closest('details');
    expect(technicalDetails).toContainElement(screen.getByText(/"synthetic": true/));
    expect(await screen.findByText('succeeded · Succeeded')).toBeTruthy();
    expect(screen.getByText('succeeded · Succeeded')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Activity' })).toBeTruthy();
    expect(screen.getAllByText('Generated media').length).toBeGreaterThan(0);
    expect(screen.getByRole('button', { name: /Fingerprinting/ })).toBeTruthy();
    expect(screen.getByRole('button', { name: /Synthetic media check/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
    expect(screen.queryByRole('button', { name: 'Run contract check' })).toBeNull();
    expect(screen.queryByText(/Event sequence numbers/)).toBeNull();
  });

  // The background activity panel's "View failures" opens Activity on failures.
  it('opens on the status a link names and asks the server for it', async () => {
    window.history.replaceState(null, '', '/admin?status=failed#operational-jobs');
    const listed: string[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const request = input instanceof Request ? input : new Request(String(input), init);
        const url = new URL(request.url);
        if (url.pathname === '/api/v1/libraries') {
          return new Response(
            JSON.stringify({
              items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
              nextCursor: null,
            })
          );
        }
        if (url.pathname.endsWith('/jobs')) listed.push(url.searchParams.get('status') ?? '');
        return new Response(JSON.stringify({ items: [], nextCursor: null }));
      })
    );
    try {
      render(
        <QueryClientProvider
          client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        >
          <JobOperationsAdmin />
        </QueryClientProvider>
      );
      expect(await screen.findByRole('combobox', { name: 'Status' })).toHaveValue('failed');
      await vi.waitFor(() => expect(listed).toContain('failed'));
    } finally {
      window.history.replaceState(null, '', '/');
    }
  });

  it.each(['no_match', 'claims_rejected', 'unknown', 'images_incomplete'])(
    'explains %s with provider and entity context beside the selected activity',
    async (outcome) => {
      const metadataJob = {
        ...job,
        id: 'metadata-job-1',
        type: 'metadata_provider',
        result: {
          providerId: 'provider-1',
          entityId: 'scene-1',
          outcome: outcome === 'images_incomplete' ? 'matched' : outcome,
          ...(outcome === 'images_incomplete'
            ? {
                galleryImportFailed: true,
                diagnostic: { code: 'image_download_failed', retryable: false },
              }
            : {}),
          completedAt: '2026-08-10T12:00:01Z',
        },
        subtasks: [],
      };
      vi.stubGlobal(
        'fetch',
        vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
          const request = input instanceof Request ? input : new Request(String(input), init);
          const url = new URL(request.url).pathname + new URL(request.url).search;
          if (url.startsWith('/api/v1/libraries?')) {
            return new Response(
              JSON.stringify({
                items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
                nextCursor: null,
              })
            );
          }
          if (url.includes('/jobs/metadata-job-1/events')) {
            return new Response(JSON.stringify({ items: [], nextAfter: 0, hasMore: false }));
          }
          if (url.endsWith('/jobs/metadata-job-1')) {
            return new Response(JSON.stringify(metadataJob));
          }
          return new Response(JSON.stringify({ items: [metadataJob], nextCursor: null }));
        })
      );
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
      });

      render(
        <QueryClientProvider client={queryClient}>
          <JobOperationsAdmin />
        </QueryClientProvider>
      );

      expect(await screen.findByRole('heading', { name: 'Metadata refresh' })).toBeTruthy();
      const label =
        outcome === 'no_match'
          ? 'No match found'
          : outcome === 'claims_rejected'
            ? 'Provider data rejected'
            : outcome === 'images_incomplete'
              ? 'Metadata saved; images need attention'
              : 'Import result unavailable';
      expect(screen.getAllByText(label).length).toBeGreaterThan(0);
      const row = screen.getByRole('button', { name: new RegExp(label) }).closest('li')!;
      expect(await within(row).findByText('Catalog provider')).toBeVisible();
      expect(within(row).getByText('scene-1')).toBeVisible();
      if (outcome === 'claims_rejected') {
        expect(
          within(row).getByText(/Provider data rejected. Metadata was not imported./)
        ).toBeVisible();
        expect(
          within(row).getByText(/did not record the rejected field or underlying reason/)
        ).toBeVisible();
        expect(
          within(row).getByRole('link', { name: 'Review metadata providers' })
        ).toHaveAttribute('href', '#metadata-providers');
      }
      if (outcome === 'images_incomplete') {
        expect(within(row).getByText('A provider image could not be downloaded.')).toBeVisible();
        expect(within(row).getByText('image_download_failed')).toBeVisible();
      }
      fireEvent.click(screen.getByText('Technical details'));
      expect(
        screen.getByText(
          new RegExp('"outcome": "' + (outcome === 'images_incomplete' ? 'matched' : outcome) + '"')
        )
      ).toBeVisible();
      expect(screen.queryByRole('alert')).toBeNull();
    }
  );
});
