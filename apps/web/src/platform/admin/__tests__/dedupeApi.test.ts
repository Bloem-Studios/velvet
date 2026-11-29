import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  discoverDedupeCandidates,
  listDedupeCandidates,
  listDedupeDecisionEvents,
  reviewDedupeCandidate,
} from '../dedupeApi';

const candidate = {
  id: 'candidate-1',
  libraryId: 'library-1',
  leftSceneId: 'scene-1',
  rightSceneId: 'scene-2',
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
      algorithm: 'fixture-phash',
      algorithmVersion: '1',
      score: 0.9,
      observations: { distance: 3 },
      observedAt: '2026-08-10T12:00:00Z',
      createdAt: '2026-08-10T12:00:00Z',
    },
  ],
};

const decision = {
  id: 'decision-1',
  candidateId: candidate.id,
  decision: 'keep_separate',
  classification: 'edition',
  actor: 'operator',
  reason: 'Alternate cut',
  evidenceRevision: 1,
  createdAt: '2026-08-10T12:01:00Z',
};

describe('dedupeApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses bounded versioned discovery, review, and history routes', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            libraryId: 'library-1',
            sceneCount: 2,
            candidateCount: 1,
            evidenceCount: 1,
            truncated: false,
            completedAt: candidate.updatedAt,
          })
        )
      )
      .mockResolvedValueOnce(new Response(JSON.stringify({ items: [candidate], nextCursor: null })))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            candidate: { ...candidate, reviewStatus: 'keep_separate', classification: 'edition' },
            decision,
          })
        )
      )
      .mockResolvedValueOnce(new Response(JSON.stringify({ items: [decision] })));
    vi.stubGlobal('fetch', fetchMock);

    await discoverDedupeCandidates('library-1');
    await listDedupeCandidates('library-1', 'pending', null);
    await reviewDedupeCandidate('library-1', candidate.id, {
      decision: 'keep_separate',
      classification: 'edition',
      evidenceRevision: 1,
      expectedReviewedRevision: 0,
      reason: 'Alternate cut',
    });
    await listDedupeDecisionEvents('library-1', candidate.id);

    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(new URL(requests[1].url).pathname + new URL(requests[1].url).search).toBe(
      '/api/v1/libraries/library-1/dedupe/candidates?status=pending&limit=20'
    );
    expect(new URL(requests[2].url).pathname).toBe(
      '/api/v1/libraries/library-1/dedupe/candidates/candidate-1/review'
    );
    expect(requests[2].method).toBe('POST');
    await expect(requests[2].json()).resolves.toEqual({
      decision: 'keep_separate',
      classification: 'edition',
      evidenceRevision: 1,
      expectedReviewedRevision: 0,
      reason: 'Alternate cut',
    });
  });
});
