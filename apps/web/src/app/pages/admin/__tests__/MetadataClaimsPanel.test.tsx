import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import MetadataClaimsPanel from '../MetadataClaimsPanel';

describe('MetadataClaimsPanel', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('compares claims, explains the winner, and applies and clears a reversible override', async () => {
    const claimResolution = {
      entityId: 'entity-1',
      field: 'name',
      source: 'provider_claim',
      providerKey: 'local-index',
      providerVersion: '1',
      claimId: 'claim-1',
      overrideId: null,
      value: 'Provider title',
      confidence: 0.9,
      authority: 10,
      candidateCount: 2,
      observedAt: '2026-08-10T12:00:00Z',
      reason: 'Selected by authority, confidence, observation time, then stable claim identity.',
    };
    let overridden = false;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      if (request.method === 'PUT') {
        overridden = true;
        return new Response(
          JSON.stringify({
            ...claimResolution,
            source: 'user_override',
            claimId: null,
            overrideId: 'override-1',
            value: 'Operator title',
            reason: 'Using the active user override.',
          })
        );
      }
      if (request.method === 'DELETE') {
        overridden = false;
        return new Response(JSON.stringify(claimResolution));
      }
      return new Response(
        JSON.stringify({
          claims: [
            {
              id: 'claim-1',
              field: 'name',
              value: 'Provider title',
              provider: 'local-index',
              providerVersion: '1',
              evidence: {},
              confidence: 0.9,
              authority: 10,
              observedAt: '2026-08-10T12:00:00Z',
              status: 'eligible',
              expiredAt: null,
            },
            {
              id: 'claim-2',
              field: 'name',
              value: 'Second title',
              provider: 'import',
              providerVersion: '2',
              evidence: {},
              confidence: 0.7,
              authority: 5,
              observedAt: '2026-08-09T12:00:00Z',
              status: 'eligible',
              expiredAt: null,
            },
          ],
          resolution: overridden
            ? {
                ...claimResolution,
                source: 'user_override',
                claimId: null,
                overrideId: 'override-1',
                value: 'Operator title',
                reason: 'Using the active user override.',
              }
            : claimResolution,
          overrideHistory: [],
        })
      );
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MetadataClaimsPanel libraryId="library-1" entityId="entity-1" />
      </QueryClientProvider>
    );

    expect(await screen.findByText('Provider title')).toBeTruthy();
    expect(screen.getByText('Second title')).toBeTruthy();
    expect(screen.getByText(claimResolution.reason)).toBeTruthy();
    expect(document.querySelector('time')).toBeNull();
    fireEvent.change(screen.getByLabelText('Override value'), {
      target: { value: 'Operator title' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Apply override' }));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([request]) => request instanceof Request && request.method === 'PUT'
        )
      ).toBe(true)
    );
    expect(await screen.findByText('Using the active user override.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Clear override' }));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([request]) => request instanceof Request && request.method === 'DELETE'
        )
      ).toBe(true)
    );
  });

  it('marks expired and provider-less claims and keeps listing them when nothing resolves', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(
        async () =>
          new Response(
            JSON.stringify({
              claims: [
                {
                  id: 'claim-expired',
                  field: 'name',
                  value: 'Expired TMDB title',
                  provider: 'tmdb',
                  providerVersion: '1',
                  evidence: {},
                  confidence: 1,
                  authority: 90,
                  observedAt: '2026-01-15T09:30:00Z',
                  status: 'expired',
                  expiredAt: '2026-07-15T09:30:01Z',
                },
                {
                  id: 'claim-manual',
                  field: 'name',
                  value: 'Manual title',
                  provider: 'manual',
                  providerVersion: 'manual-v1',
                  evidence: {},
                  confidence: 1,
                  authority: 100,
                  observedAt: '2026-08-10T12:00:00Z',
                  status: 'no_provider',
                  expiredAt: null,
                },
              ],
              resolution: null,
              overrideHistory: [],
            })
          )
      )
    );
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={queryClient}>
        <MetadataClaimsPanel libraryId="library-1" entityId="entity-1" />
      </QueryClientProvider>
    );

    expect(await screen.findByText('Expired TMDB title')).toBeTruthy();
    const expiredAt = document.querySelector('time[datetime="2026-07-15T09:30:01Z"]');
    expect(expiredAt?.textContent).toContain('2026');
    expect(expiredAt?.parentElement?.textContent).toMatch(/^Expired /);
    expect(screen.getByText('Manual title')).toBeTruthy();
    expect(screen.getByText('No provider in this library')).toBeTruthy();
    expect(screen.getByText('No claim currently resolves this field.')).toBeTruthy();
  });
});
