import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import DedupeReviewAdmin from '../DedupeReviewAdmin';

describe('DedupeReviewAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('explains evidence and persists a keep-separate classification without deletion', async () => {
    const candidate = {
      id: 'candidate-1',
      libraryId: 'library-1',
      leftSceneId: 'scene-1080',
      rightSceneId: 'scene-vr',
      suggestedRelationship: 'alternate_encode',
      score: 0.88,
      evidenceRevision: 1,
      reviewStatus: 'pending',
      reviewedRevision: 0,
      createdAt: '2026-08-10T12:00:00Z',
      updatedAt: '2026-08-10T12:00:00Z',
      evidence: [
        {
          id: 'evidence-1',
          kind: 'perceptual_video',
          algorithm: 'velvet-video-phash',
          algorithmVersion: '1',
          score: 0.9,
          observations: { distance: 3 },
          observedAt: '2026-08-10T12:00:00Z',
          createdAt: '2026-08-10T12:00:00Z',
        },
      ],
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url =
        input instanceof Request
          ? new URL(input.url).pathname + new URL(input.url).search
          : String(input);
      if (url.startsWith('/api/v1/libraries?')) {
        return new Response(
          JSON.stringify({
            items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
            nextCursor: null,
          })
        );
      }
      if (url.includes('/decisions')) return new Response(JSON.stringify({ items: [] }));
      if (url.endsWith('/review')) {
        return new Response(
          JSON.stringify({
            candidate: { ...candidate, reviewStatus: 'keep_separate', classification: 'edition' },
            decision: {
              id: 'decision-1',
              candidateId: candidate.id,
              decision: 'keep_separate',
              classification: 'edition',
              actor: 'operator',
              reason: 'Different cut',
              evidenceRevision: 1,
              createdAt: candidate.updatedAt,
            },
          })
        );
      }
      return new Response(JSON.stringify({ items: [candidate], nextCursor: null }));
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <DedupeReviewAdmin />
      </QueryClientProvider>
    );

    expect(await screen.findByText('Alternate encode candidate')).toBeTruthy();
    expect(screen.getByText(/no file is moved or deleted here/i)).toBeTruthy();
    expect(screen.getByText('velvet-video-phash · version 1')).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Classification'), { target: { value: 'edition' } });
    fireEvent.change(screen.getByLabelText('Review note'), { target: { value: 'Different cut' } });
    fireEvent.click(screen.getByRole('button', { name: 'Keep separate' }));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([request]) =>
            request instanceof Request &&
            request.method === 'POST' &&
            request.url.endsWith('/dedupe/candidates/candidate-1/review')
        )
      ).toBe(true)
    );
  });
});
