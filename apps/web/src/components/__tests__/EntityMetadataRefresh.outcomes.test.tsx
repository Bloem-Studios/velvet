import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest';

import EntityMetadataRefresh from '../EntityMetadataRefresh';
import ReviewInboxAdmin from '../../app/pages/admin/ReviewInboxAdmin';
import { METADATA_JOB_TIMEOUT_MS } from '../../platform/admin/waitForMetadataJob';

const timestamp = '2026-09-08T12:00:00Z';
const provider = {
  id: 'provider-1',
  libraryId: 'library-1',
  key: 'catalog',
  name: 'Catalog provider',
  version: '1',
  adapter: 'stash_box',
  contentProfile: 'general',
  endpoint: 'https://catalog.example',
  allowedFields: ['title'],
  imageHosts: [],
  enabled: true,
  outboundEnabled: true,
  includeDrafts: false,
  includeFingerprints: false,
  secretConfigured: false,
  timeoutMs: 5000,
  maxRetries: 0,
  maxResultBytes: 65536,
  requestBudget: 25,
  autoGalleryPull: false,
  refreshIntervalHours: 24,
  retentionPolicy: 'permanent',
  termsAcceptedAt: null,
  attribution: '',
  createdAt: timestamp,
  updatedAt: timestamp,
};
const job = {
  id: 'job-1',
  libraryId: 'library-1',
  type: 'metadata_provider',
  idempotencyKey: 'refresh-1',
  parentJobId: '',
  status: 'succeeded',
  progress: { current: 1, total: 1, unit: 'entity' },
  attempt: 1,
  maxAttempts: 3,
  cancellationRequestedAt: null,
  error: { code: '', message: '' },
  startedAt: timestamp,
  completedAt: timestamp,
  createdAt: timestamp,
  updatedAt: timestamp,
  subtasks: [],
};

const candidate = {
  id: 'candidate-1',
  providerId: 'provider-1',
  libraryId: 'library-1',
  entityId: 'scene-1',
  entityKind: 'scene',
  externalId: 'remote-1',
  displayName: 'Provider scene',
  status: 'pending',
  available: true,
  reviewedBy: '',
  evidence: {},
  observedAt: timestamp,
  reviewedAt: null,
  updatedAt: timestamp,
};

// Each provider's row says what happened to it; the section only counts problems.
const row = (name: string) => screen.getByRole('group', { name });

const renderOutcome = (
  result: unknown,
  {
    withCandidate = false,
    otherResult,
    otherFailure,
    withInbox = false,
    replaceAfterSecondJob = false,
    holdFirstJob = false,
    transientStatusFailure = false,
  }: {
    withCandidate?: boolean;
    otherResult?: unknown;
    otherFailure?: 'start' | 'worker';
    withInbox?: boolean;
    replaceAfterSecondJob?: boolean;
    holdFirstJob?: boolean;
    transientStatusFailure?: boolean;
  } = {}
) => {
  // The server re-observes a candidate on every provider run, so a search
  // returns it with a newer observedAt than the stored copy.
  let runs = 0;
  let secondCompleted = false;
  let secondJobReads = 0;
  let finishRefresh: (() => void) | undefined;
  let finishSearch: (() => void) | undefined;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request) => {
      const url = new URL(input.url);
      const json = (value: unknown, status = 200) =>
        new Response(JSON.stringify(value), {
          status,
          headers: { 'Content-Type': 'application/json' },
        });
      if (url.pathname.endsWith('/scenes'))
        return json({
          items: [
            {
              id: 'scene-1',
              libraryId: 'library-1',
              title: 'Test scene',
              studios: [],
              artworkState: 'ready',
            },
          ],
          total: 1,
          nextCursor: null,
        });
      if (url.pathname.endsWith('/metadata/providers'))
        return json({
          items: [
            provider,
            ...(otherResult
              ? [{ ...provider, id: 'provider-2', key: 'other', name: 'Other provider' }]
              : []),
          ],
        });
      if (url.pathname.endsWith('/match-evidence')) {
        return json({ titleHints: [], studioHints: [], fingerprints: [] });
      }
      if (url.pathname.endsWith('/events')) return json({ items: [] });
      if (url.pathname.endsWith('/matches'))
        return json({
          items: withCandidate
            ? [
                {
                  ...candidate,
                  ...(secondCompleted
                    ? {
                        id: 'candidate-2',
                        externalId: 'remote-2',
                        displayName: 'Updated provider scene',
                      }
                    : {}),
                  observedAt: new Date(Date.parse(timestamp) + runs).toISOString(),
                },
              ]
            : [],
        });
      if (url.pathname.endsWith('/matches/candidate-1/review') && input.method === 'POST') {
        return json({
          ...candidate,
          status: 'matched',
          reviewedBy: 'admin',
          reviewedAt: timestamp,
        });
      }
      if (url.pathname.endsWith('/runs') && input.method === 'POST') {
        runs += 1;
        if (otherFailure === 'start' && url.pathname.includes('/provider-2/')) {
          return json({ error: { code: 'unavailable', message: 'Provider unavailable' } }, 503);
        }
        return json(
          {
            ...job,
            id: `job-${runs}`,
            status: 'queued',
            result: null,
          },
          202
        );
      }
      if (url.pathname.endsWith('/jobs/job-1')) {
        // A response already in transit can arrive even after browser cancellation.
        if (holdFirstJob)
          await new Promise<void>((resolve) => {
            finishSearch = resolve;
          });
        return json({ ...job, result });
      }
      if (url.pathname.endsWith('/jobs/job-2')) {
        secondJobReads++;
        if (transientStatusFailure && secondJobReads === 1)
          return json({ error: { code: 'unavailable' } }, 503);
        if (replaceAfterSecondJob) {
          await new Promise<void>((resolve, reject) => {
            finishRefresh = () => {
              secondCompleted = true;
              resolve();
            };
            input.signal.addEventListener('abort', () => reject(input.signal.reason), {
              once: true,
            });
          });
        }
        return json({
          ...job,
          id: 'job-2',
          result: otherResult ?? result,
          ...(otherFailure === 'worker'
            ? {
                status: 'failed',
                error: { code: 'provider_failed', message: 'Provider unavailable' },
              }
            : {}),
        });
      }
      throw new Error(`Unexpected test request: ${input.method} ${url.pathname}`);
    })
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      {withInbox ? (
        <ReviewInboxAdmin libraryId="library-1" />
      ) : (
        <EntityMetadataRefresh
          libraryId="library-1"
          entityId="scene-1"
          entityName="Test scene"
          entityKind="scene"
        />
      )}
    </QueryClientProvider>
  );
  onTestFinished(() => {
    finishSearch?.();
    finishRefresh?.();
    client.clear();
  });
  return { client, finishRefresh: () => finishRefresh?.(), finishSearch: () => finishSearch?.() };
};

describe('scene metadata refresh business outcomes', () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each(['entity refresh', 'inbox bulk refresh'] as const)(
    'replaces mounted search choices after %s finishes its durable job',
    async (action) => {
      const bulk = action === 'inbox bulk refresh';
      const { finishRefresh } = renderOutcome(
        { outcome: 'review_required' },
        {
          withCandidate: true,
          withInbox: bulk,
          replaceAfterSecondJob: true,
          transientStatusFailure: bulk,
        }
      );
      if (bulk) fireEvent.click(await screen.findByRole('button', { name: 'Review match' }));
      fireEvent.click(await screen.findByRole('button', { name: 'Find match — Catalog provider' }));
      expect(await screen.findByRole('option', { name: 'Provider scene' })).toBeVisible();
      // Search has settled. A refresh must replace this mounted query's results, including
      // the choices remembered by the completed search, only after Core finishes the job.
      await waitFor(() =>
        expect(screen.getByRole('button', { name: 'Search Catalog provider' })).toBeEnabled()
      );
      if (bulk) {
        fireEvent.click(screen.getByRole('checkbox', { name: 'Select Test scene' }));
        fireEvent.click(screen.getByRole('button', { name: 'Refresh selected metadata (1)' }));
        expect(await screen.findByRole('list', { name: 'Refresh outcomes' })).toHaveTextContent(
          '1 of 1 refresh jobs started'
        );
      } else {
        fireEvent.click(screen.getByRole('button', { name: 'Refresh metadata' }));
      }
      await waitFor(() =>
        expect(
          vi
            .mocked(fetch)
            .mock.calls.filter(([input]) =>
              new URL((input as Request).url).pathname.endsWith('/jobs/job-2')
            )
        ).toHaveLength(bulk ? 2 : 1)
      );
      expect(screen.getByRole('option', { name: 'Provider scene' })).toBeVisible();
      expect(
        screen.queryByRole('option', { name: 'Updated provider scene' })
      ).not.toBeInTheDocument();
      await act(async () => finishRefresh());
      expect(await screen.findByRole('option', { name: 'Updated provider scene' })).toBeVisible();
      expect(screen.queryByRole('option', { name: 'Provider scene' })).not.toBeInTheDocument();
    }
  );

  it('supersedes a pending search without letting its late response replace refreshed choices', async () => {
    const { finishRefresh, finishSearch } = renderOutcome(
      { outcome: 'review_required' },
      {
        withCandidate: true,
        replaceAfterSecondJob: true,
        holdFirstJob: true,
      }
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Find match — Catalog provider' }));
    await waitFor(() =>
      expect(
        vi
          .mocked(fetch)
          .mock.calls.some(([input]) =>
            new URL((input as Request).url).pathname.endsWith('/jobs/job-1')
          )
      ).toBe(true)
    );
    fireEvent.click(screen.getByRole('button', { name: 'Refresh metadata' }));
    await waitFor(() =>
      expect(
        vi
          .mocked(fetch)
          .mock.calls.some(([input]) =>
            new URL((input as Request).url).pathname.endsWith('/jobs/job-2')
          )
      ).toBe(true)
    );
    await act(async () => finishRefresh());
    expect(await screen.findByRole('option', { name: 'Updated provider scene' })).toBeVisible();
    await act(async () => finishSearch());
    expect(screen.getByRole('option', { name: 'Updated provider scene' })).toBeVisible();
    expect(screen.queryByRole('option', { name: 'Provider scene' })).not.toBeInTheDocument();
    expect(screen.queryByText('Try again')).not.toBeInTheDocument();
  });

  it('reports rejected provider data instead of a successful import when the worker succeeds', async () => {
    renderOutcome({ providerId: 'provider-1', entityId: 'scene-1', outcome: 'claims_rejected' });
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
    expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
    expect(row('Catalog provider')).toHaveTextContent('Provider data rejected');
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('distinguishes saved identity from rejected metadata after matching a candidate', async () => {
    renderOutcome(
      { providerId: 'provider-1', entityId: 'scene-1', outcome: 'claims_rejected' },
      { withCandidate: true }
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Find match — Catalog provider' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Provider scene' }));
    fireEvent.click(
      screen.getByRole('button', { name: 'Match Provider scene — Catalog provider' })
    );
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Match saved; import needs attention'
    );
    expect(screen.getByRole('alert')).toHaveTextContent('Provider data rejected');
    expect(screen.getByRole('link', { name: 'View Activity' })).toHaveAttribute(
      'href',
      '/admin#operational-jobs'
    );
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Change match — Catalog provider' })).toHaveAttribute(
      'aria-expanded',
      'false'
    );
    expect(screen.getByText('remote-1')).toBeVisible();
  });

  it('retains the saved-match explanation when its import observation deadline expires', async () => {
    renderOutcome({ outcome: 'applied' }, { withCandidate: true, replaceAfterSecondJob: true });
    fireEvent.click(await screen.findByRole('button', { name: 'Find match — Catalog provider' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Provider scene' }));
    vi.useFakeTimers();
    onTestFinished(() => vi.useRealTimers());
    await act(async () => {
      fireEvent.click(
        screen.getByRole('button', { name: 'Match Provider scene — Catalog provider' })
      );
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByRole('button', { name: 'Change match — Catalog provider' })).toHaveAttribute(
      'aria-expanded',
      'false'
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(METADATA_JOB_TIMEOUT_MS);
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(screen.getByRole('alert')).toHaveTextContent('Match saved; import needs attention');
    expect(screen.getByRole('link', { name: 'View Activity' })).toHaveAttribute(
      'href',
      '/admin#operational-jobs'
    );
    expect(screen.getByText('remote-1')).toBeVisible();
  });

  it('explains a saved match whose gallery catalog import failed', async () => {
    renderOutcome(
      {
        providerId: 'provider-1',
        entityId: 'scene-1',
        outcome: 'matched',
        galleryImportFailed: true,
        diagnostic: { code: 'gallery_persist_failed', retryable: false },
      },
      { withCandidate: true }
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Find match — Catalog provider' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Provider scene' }));
    fireEvent.click(
      screen.getByRole('button', { name: 'Match Provider scene — Catalog provider' })
    );
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Match saved; import needs attention');
    expect(alert).toHaveTextContent('images could not be saved to the library');
    expect(alert).toHaveTextContent('Use Refresh metadata to retry');
  });

  it.each([
    ['no_match', 'No match'],
    ['review_required', 'Review required'],
  ])('shows the %s outcome as the row state, not an error', async (outcome, label) => {
    renderOutcome({ providerId: 'provider-1', entityId: 'scene-1', outcome });
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
    expect(await within(row('Catalog provider')).findByText(label)).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(row('Catalog provider')).not.toHaveTextContent('Error');
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it.each([
    ['match_rejected', 'Match rejected'],
    [undefined, 'Import result unavailable'],
    ['future_outcome', 'Import result unavailable'],
  ])('does not claim an import for the %s outcome', async (outcome, message) => {
    renderOutcome({ providerId: 'provider-1', entityId: 'scene-1', outcome });
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
    expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
    expect(row('Catalog provider')).toHaveTextContent(message);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('reports imported metadata with incomplete provider images as partial', async () => {
    renderOutcome({
      providerId: 'provider-1',
      entityId: 'scene-1',
      outcome: 'matched',
      galleryImportFailed: true,
      diagnostic: { code: 'image_download_failed', retryable: false },
    });
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
    expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
    expect(row('Catalog provider')).toHaveTextContent(
      'The match and metadata were saved, but provider images could not be downloaded.'
    );
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('names the provider whose import needs attention when another provider imports successfully', async () => {
    renderOutcome({ outcome: 'claims_rejected' }, { otherResult: { outcome: 'matched' } });
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
    expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
    expect(row('Catalog provider')).toHaveTextContent('Provider data rejected');
    expect(row('Other provider')).not.toHaveTextContent('Provider data rejected');
  });

  it.each(['true', null])(
    'does not claim success when the image-import status is malformed: %s',
    async (galleryImportFailed) => {
      renderOutcome({ outcome: 'matched', galleryImportFailed });
      fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
      expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
      expect(row('Catalog provider')).toHaveTextContent('Import result unavailable');
      expect(screen.queryByRole('status')).not.toBeInTheDocument();
    }
  );

  it.each([
    ['start', 'Refresh could not be completed. Check Activity before retrying.'],
    ['worker', 'Other provider could not complete the request. Try again later.'],
  ] as const)(
    'gives the reason only on the provider whose %s fails during a mixed refresh',
    async (otherFailure, reason) => {
      renderOutcome({ outcome: 'matched' }, { otherResult: {}, otherFailure });
      fireEvent.click(await screen.findByRole('button', { name: 'Refresh metadata' }));
      expect(await screen.findByRole('alert')).toHaveTextContent("1 provider couldn't refresh.");
      expect(row('Other provider')).toHaveTextContent(reason);
      expect(row('Catalog provider')).not.toHaveTextContent(reason);
      expect(row('Catalog provider')).not.toHaveTextContent('Error');
    }
  );
});
