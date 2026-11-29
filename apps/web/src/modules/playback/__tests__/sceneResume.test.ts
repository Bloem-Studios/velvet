import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const isSessionAuthenticated = vi.fn(async () => true);
const getSceneResume = vi.fn();
const listAccountContinue = vi.fn();
const loadLocalPlaybackProgress = vi.fn(async () => [] as unknown[]);

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: (...args: unknown[]) => isSessionAuthenticated(...args),
}));
vi.mock('../../../platform/velvet/accountStateSdk', () => ({
  getSceneResume: (...args: unknown[]) => getSceneResume(...args),
  listAccountContinue: (...args: unknown[]) => listAccountContinue(...args),
}));
vi.mock('../../user-data/localPlaybackProgress', () => ({
  loadLocalPlaybackProgress: (...args: unknown[]) => loadLocalPlaybackProgress(...args),
}));

import { readSceneResume, SCENE_RESUME_CONTINUE_PAGE_LIMIT } from '../scenePlayback';
import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';

const unavailable = (code: string) =>
  new VelvetSdkError('Unavailable', code, { status: 503, method: 'GET' });
const serverError = () =>
  new VelvetSdkError('Internal error', 'internal', { status: 500, method: 'GET' });
const browserProgress = [
  { sceneId: 'scene-1', positionSeconds: 33, durationSeconds: 100, completed: false, updatedAt: 1 },
];
const continueItem = (sceneId: string, positionMs: number) => ({
  scene: { id: sceneId },
  positionMs,
  durationMs: 100_000,
  updatedAt: '',
});
const read = (signal = new AbortController().signal) =>
  readSceneResume({ libraryId: 'library-1', sceneId: 'scene-1', signal });

// Retries pause 200 ms, then 400 ms. Fake timers step to just before and just after each
// pause, so a change to either delay fails here.
const readThroughBackoff = async (reads: ReturnType<typeof vi.fn>, readsBefore = 0) => {
  const pending = read();
  pending.catch(() => undefined);
  const expectReads = (count: number) => expect(reads).toHaveBeenCalledTimes(readsBefore + count);
  await vi.advanceTimersByTimeAsync(0);
  expectReads(1);
  await vi.advanceTimersByTimeAsync(199);
  expectReads(1);
  await vi.advanceTimersByTimeAsync(1);
  expectReads(2);
  await vi.advanceTimersByTimeAsync(399);
  expectReads(2);
  await vi.advanceTimersByTimeAsync(1);
  expectReads(3);
  return pending;
};

describe('readSceneResume', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.clearAllMocks();
    getSceneResume.mockReset();
    listAccountContinue.mockReset();
    isSessionAuthenticated.mockResolvedValue(true);
    loadLocalPlaybackProgress.mockResolvedValue([]);
  });

  it('reads the signed-in position from Velvet Core', async () => {
    getSceneResume.mockResolvedValue({ positionMs: 42_000, durationMs: 100_000, updatedAt: '' });

    await expect(read()).resolves.toEqual({ kind: 'saved', seconds: 42, store: 'core' });
    expect(getSceneResume).toHaveBeenCalledWith('library-1', 'scene-1', expect.any(AbortSignal));
    expect(loadLocalPlaybackProgress).not.toHaveBeenCalled();
  });

  it('knows there is no position when Velvet Core holds none for the scene', async () => {
    getSceneResume.mockResolvedValue(null);

    await expect(read()).resolves.toEqual({ kind: 'none', store: 'core' });
  });

  it('retries a transient read failure and then resumes', async () => {
    getSceneResume
      .mockRejectedValueOnce(serverError())
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValueOnce({ positionMs: 1_800_000, durationMs: 3_600_000, updatedAt: '' });

    await expect(readThroughBackoff(getSceneResume)).resolves.toEqual({
      kind: 'saved',
      seconds: 1800,
      store: 'core',
    });
    expect(getSceneResume).toHaveBeenCalledTimes(3);
  });

  it('reports an unknown position when every read attempt fails', async () => {
    getSceneResume.mockRejectedValue(serverError());

    await expect(readThroughBackoff(getSceneResume)).resolves.toEqual({ kind: 'unknown' });
    expect(getSceneResume).toHaveBeenCalledTimes(3);
  });

  it('does not retry a refusal that a retry cannot change', async () => {
    getSceneResume.mockRejectedValue(
      new VelvetSdkError('Forbidden', 'forbidden', { status: 403, method: 'GET' })
    );

    await expect(read()).resolves.toEqual({ kind: 'unknown' });
    expect(getSceneResume).toHaveBeenCalledTimes(1);
  });

  it('stops when the scene closes instead of reporting an answer', async () => {
    const controller = new AbortController();
    getSceneResume.mockImplementation(async () => {
      controller.abort();
      throw serverError();
    });

    await expect(read(controller.signal)).rejects.toBeDefined();
    expect(getSceneResume).toHaveBeenCalledTimes(1);
  });

  it('uses this browser’s position when Velvet Core holds no user data', async () => {
    getSceneResume.mockRejectedValue(unavailable('user_data_unavailable'));
    loadLocalPlaybackProgress.mockResolvedValue(browserProgress);

    await expect(read()).resolves.toEqual({ kind: 'saved', seconds: 33, store: 'browser' });
  });

  it('reads only this browser when signed out', async () => {
    isSessionAuthenticated.mockResolvedValue(false);
    loadLocalPlaybackProgress.mockResolvedValue(browserProgress);

    await expect(read()).resolves.toEqual({ kind: 'saved', seconds: 33, store: 'browser' });
    expect(getSceneResume).not.toHaveBeenCalled();
  });

  describe('while the user-data plugin needs upgrading', () => {
    afterEach(() => {
      getSceneResume.mockReset();
    });

    it('finds the position on the first Continue page', async () => {
      getSceneResume.mockRejectedValue(unavailable('user_data_upgrade_required'));
      listAccountContinue.mockResolvedValue({
        items: [continueItem('scene-1', 12_000)],
        nextCursor: null,
      });

      await expect(read()).resolves.toEqual({ kind: 'saved', seconds: 12, store: 'core' });
      expect(loadLocalPlaybackProgress).not.toHaveBeenCalled();
    });

    it('follows Continue past the first page to find the position', async () => {
      getSceneResume.mockRejectedValue(unavailable('user_data_upgrade_required'));
      listAccountContinue.mockImplementation(
        async (_signal: AbortSignal, page?: { cursor?: string }) =>
          page?.cursor === 'page-2'
            ? { items: [continueItem('scene-1', 1_800_000)], nextCursor: null }
            : { items: [continueItem('scene-other', 5_000)], nextCursor: 'page-2' }
      );

      await expect(read()).resolves.toEqual({ kind: 'saved', seconds: 1800, store: 'core' });
      expect(listAccountContinue).toHaveBeenCalledTimes(2);
      expect(listAccountContinue).toHaveBeenLastCalledWith(
        expect.any(AbortSignal),
        expect.objectContaining({ cursor: 'page-2' })
      );
    });

    it('knows there is no position once Continue ends without the scene', async () => {
      getSceneResume.mockRejectedValue(unavailable('user_data_upgrade_required'));
      listAccountContinue.mockImplementation(
        async (_signal: AbortSignal, page?: { cursor?: string }) =>
          page?.cursor === 'page-2'
            ? { items: [], nextCursor: null }
            : { items: [continueItem('scene-other', 5_000)], nextCursor: 'page-2' }
      );

      await expect(read()).resolves.toEqual({ kind: 'none', store: 'core' });
    });

    it('reports an unknown position when Continue goes on past the page bound', async () => {
      getSceneResume.mockRejectedValue(unavailable('user_data_upgrade_required'));
      let page = 0;
      listAccountContinue.mockImplementation(async () => {
        page += 1;
        return { items: [continueItem(`scene-${page + 100}`, 5_000)], nextCursor: `p${page}` };
      });

      await expect(read()).resolves.toEqual({ kind: 'unknown' });
      expect(listAccountContinue).toHaveBeenCalledTimes(SCENE_RESUME_CONTINUE_PAGE_LIMIT);
    });

    it('reports an unknown position when a Continue page cannot be read', async () => {
      getSceneResume.mockRejectedValue(unavailable('user_data_upgrade_required'));
      listAccountContinue
        .mockResolvedValueOnce({ items: [continueItem('scene-other', 5_000)], nextCursor: 'p2' })
        .mockRejectedValue(serverError());

      await expect(readThroughBackoff(listAccountContinue, 1)).resolves.toEqual({
        kind: 'unknown',
      });
      expect(listAccountContinue).toHaveBeenCalledTimes(4);
    });
  });
});
