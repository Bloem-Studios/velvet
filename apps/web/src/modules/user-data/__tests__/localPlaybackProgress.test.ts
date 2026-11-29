import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const sessionUser = vi.fn(async (): Promise<{ id: string; sub?: string } | null> => null);

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  getAuthenticatedSessionUser: () => sessionUser(),
}));

import { accountSubject } from '../../../platform/query/accountSubject';
import { observeOfflineAccount } from '../accountState';
import { playbackProgressCollection } from '../localUserDataCollections';
import { loadLocalPlaybackProgress, saveBrowserProgress } from '../localPlaybackProgress';

const signInAs = (user: { id: string; sub?: string } | null) => {
  sessionUser.mockResolvedValue(user);
  observeOfflineAccount(accountSubject(user));
};

const progress = (sceneId: string, positionSeconds: number) => ({
  sceneId,
  positionSeconds,
  durationSeconds: 100,
  completed: false,
  updatedAt: 20,
});

describe('browser playback progress', () => {
  beforeEach(() => signInAs(null));
  afterEach(async () => {
    vi.restoreAllMocks();
    signInAs(null);
    await Promise.all(
      playbackProgressCollection.toArray.map((item) =>
        playbackProgressCollection.delete(item.sceneId)
      )
    );
    localStorage.clear();
  });

  it('never reads progress from the user-data plugin resource', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    await saveBrowserProgress(progress('browser', 80));

    const saved = await loadLocalPlaybackProgress('unavailable');

    expect(fetchSpy).not.toHaveBeenCalled();
    expect(saved.map((item) => item.sceneId)).toEqual(['browser']);
  });

  it('keeps each signed-in account apart from other accounts and from signed-out use', async () => {
    await saveBrowserProgress(progress('signed-out', 10));
    signInAs({ id: 'alice', sub: 'alice-sub' });
    await saveBrowserProgress(progress('alice', 20));
    signInAs({ id: 'bob', sub: 'bob-sub' });
    await saveBrowserProgress(progress('bob', 30));

    expect((await loadLocalPlaybackProgress('x')).map((item) => item.sceneId)).toEqual(['bob']);
    signInAs({ id: 'alice', sub: 'alice-sub' });
    expect((await loadLocalPlaybackProgress('x')).map((item) => item.sceneId)).toEqual(['alice']);
    signInAs(null);
    expect((await loadLocalPlaybackProgress('x')).map((item) => item.sceneId)).toEqual([
      'signed-out',
    ]);
  });

  it('does not persist progress in a new account when the session changes during the save', async () => {
    signInAs({ id: 'alice', sub: 'alice-sub' });
    const gate = Promise.withResolvers<{ id: string; sub: string }>();
    sessionUser.mockReturnValueOnce(gate.promise);
    const saved = saveBrowserProgress(progress('alice-only', 20));
    signInAs({ id: 'bob', sub: 'bob-sub' });
    gate.resolve({ id: 'bob', sub: 'bob-sub' });
    await expect(saved).rejects.toMatchObject({ name: 'AccountChangedError' });
    expect(
      (await loadLocalPlaybackProgress('unavailable')).map(({ sceneId }) => sceneId)
    ).not.toContain('alice-only');
  });

  it('never stores an account identifier in the clear', async () => {
    signInAs({ id: 'alice@example.com', sub: 'alice@example.com' });
    await saveBrowserProgress(progress('alice', 20));
    await new Promise((resolve) => setTimeout(resolve, 0));

    const keys = Array.from(
      { length: localStorage.length },
      (_, index) => localStorage.key(index) ?? ''
    );
    expect(keys.some((key) => key.includes('alice'))).toBe(false);
    expect(keys.some((key) => key.startsWith('stash.userData.playbackProgress.v1.account.'))).toBe(
      true
    );
  });

  it('reads progress this browser saved before a reload', async () => {
    await saveBrowserProgress(progress('persisted', 80));
    await new Promise((resolve) => setTimeout(resolve, 0));

    vi.resetModules();
    const reloaded = await import('../localPlaybackProgress');

    expect(await reloaded.loadLocalPlaybackProgress('unavailable')).toEqual([
      expect.objectContaining({ sceneId: 'persisted', positionSeconds: 80 }),
    ]);
  });
});
