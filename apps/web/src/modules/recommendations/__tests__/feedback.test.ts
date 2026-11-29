import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { queryClient } from '../../../platform/query/client';
import { resetUserDataHome } from '../../user-data/userDataHome';
import { resolveCurrentAccountBucket } from '../../user-data/accountBuckets';
import { observeOfflineAccount, retireOfflineAccount } from '../../user-data/accountSync';
import {
  applyRecommendationFeedback,
  readRecommendationFeedback,
  updateRecommendationFeedback,
  clearBrowserRecommendationFeedback,
} from '../../user-data/recommendationFeedback';

beforeEach(() => {
  localStorage.clear();
  queryClient.clear();
  resetUserDataHome();
  observeOfflineAccount(null);
});
afterEach(() => {
  retireOfflineAccount();
  queryClient.clear();
  vi.restoreAllMocks();
});
it('keeps browser choices private, immediately hides a scene, demotes entities and supports undo/erasure', async () => {
  const paths: string[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = new URL(input instanceof Request ? input.url : String(input), location.origin)
      .pathname;
    paths.push(path);
    if (path === '/auth/user') return Response.json({ authenticated: false });
    if (path === '/api/v1/system/info')
      return Response.json({ userData: { available: false, enabled: true } });
    throw new Error(`Unexpected request ${path}`);
  });
  const scenes = [
    { id: 'hidden', title: 'Same title', libraryId: 'library' },
    {
      id: 'less',
      title: 'Same title',
      libraryId: 'library',
      studio: { id: 'studio', name: 'Studio' },
    },
    { id: 'other', title: 'Same title', libraryId: 'library' },
    { id: 'liked', title: 'Same title', libraryId: 'library' },
  ];
  await updateRecommendationFeedback({
    action: 'dismiss',
    kind: 'scene',
    id: 'hidden',
    libraryId: 'library',
  });
  await updateRecommendationFeedback({
    action: 'less',
    kind: 'studio',
    id: 'studio',
    libraryId: 'library',
  });
  await updateRecommendationFeedback({
    action: 'more',
    kind: 'scene',
    id: 'liked',
    libraryId: 'library',
  });
  expect(
    applyRecommendationFeedback(scenes, await readRecommendationFeedback()).map((s) => s.id)
  ).toEqual(['liked', 'other', 'less']);
  expect(paths.every((path) => !path.includes('recommendation-feedback'))).toBe(true);
  await updateRecommendationFeedback({
    action: 'remove',
    kind: 'scene',
    id: 'hidden',
    libraryId: 'library',
  });
  expect(
    applyRecommendationFeedback(scenes, await readRecommendationFeedback()).map((s) => s.id)
  ).toContain('hidden');
  // Signed-out use is an account of its own: the clear removes its bucket.
  retireOfflineAccount();
  observeOfflineAccount(null);
  clearBrowserRecommendationFeedback(await resolveCurrentAccountBucket());
  expect(await readRecommendationFeedback()).toEqual([]);
});

it('matches secondary canonical studios for feedback', () => {
  const scene = {
    id: 'scene',
    title: 'Scene',
    libraryId: 'library',
    studio: { id: 'one', name: 'One' },
    studios: [
      { id: 'one', name: 'One' },
      { id: 'two', name: 'Two' },
    ],
  };
  const feedback = [
    {
      action: 'less' as const,
      kind: 'studio' as const,
      id: 'two',
      libraryId: 'library',
      updatedAt: new Date().toISOString(),
    },
  ];
  expect(
    applyRecommendationFeedback(
      [scene, { id: 'other', title: 'Other', libraryId: 'library' }],
      feedback
    ).map((s) => s.id)
  ).toEqual(['other', 'scene']);
});

it('keeps legacy account history on its provider when measured watching is unsupported', async () => {
  const writes: Record<string, unknown>[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request = input instanceof Request ? input : null;
    const path = new URL(request?.url ?? String(input), location.origin).pathname;
    if (path === '/auth/user')
      return Response.json({
        authenticated: true,
        user: { id: 'alice', sub: 'alice', issuer: 'https://auth.test' },
      });
    if (path === '/api/v1/system/info')
      return Response.json({ userData: { available: true, enabled: true } });
    // The account's clear generations: history's is 4.
    if (path === '/api/v1/user-data')
      return Response.json({ clearGenerations: { history: 4, settings: 0 } });
    if (path === '/api/v1/history/scene') {
      const url = new URL(request?.url ?? String(input), location.origin);
      if (url.searchParams.get('clearGeneration') !== '4')
        return Response.json({ error: { code: 'clear_generation_required' } }, { status: 428 });
      writes.push(JSON.parse(request ? await request.clone().text() : String(init?.body)));
      return new Response(null, { status: 204 });
    }
    throw new Error(`Unexpected ${path}`);
  });
  const { recordViewingHistory } = await import('../../../platform/velvet/accountCollectionsSdk');
  const { resolveUserDataHome } = await import('../../user-data/userDataHome');
  await recordViewingHistory('scene', {
    plays: 0,
    watchedSeconds: 90,
    durationSeconds: 100,
    activeWatchSeconds: 2,
  });
  expect(writes).toEqual([{ plays: 0, watchedSeconds: 90, durationSeconds: 100 }]);
  expect(await resolveUserDataHome()).toBe('core');
});
