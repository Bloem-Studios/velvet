import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

type ViewingHistoryModule = typeof import('../viewingHistory');

const loadFreshOwner = async (): Promise<ViewingHistoryModule> => {
  vi.resetModules();
  const { observeOfflineAccount } = await import('../accountState');
  observeOfflineAccount(null);
  return import('../viewingHistory');
};

const flushPersistence = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('viewing history owner', () => {
  let owner: ViewingHistoryModule;

  beforeEach(async () => {
    localStorage.clear();
    sessionStorage.clear();
    localStorage.setItem('sessionMode', 'local');
    owner = await loadFreshOwner();
  });

  afterEach(() => {
    owner.clearViewingHistory();
    localStorage.clear();
  });

  it('migrates legacy viewingHistory entries once and removes the legacy key', async () => {
    localStorage.setItem(
      'viewingHistory',
      JSON.stringify([
        {
          id: 'legacy-1',
          title: 'First',
          viewedAt: 1_700_000_000_000,
          tags: [{ id: 'tag-1', name: 'Tag' }],
          paths: { screenshot: '/one.jpg' },
        },
        { id: 'legacy-2', title: 'Second', viewedAt: 1_700_000_100_000, rewatched: true },
        { title: 'missing id' },
      ])
    );
    owner = await loadFreshOwner();

    const history = owner.readViewingHistory();

    expect(history).toEqual([
      expect.objectContaining({
        id: 'legacy-1',
        title: 'First',
        viewedAt: 1_700_000_000_000,
        tags: [{ id: 'tag-1', name: 'Tag' }],
        paths: { screenshot: '/one.jpg' },
      }),
      expect.objectContaining({ id: 'legacy-2', title: 'Second', rewatched: true }),
    ]);
    expect(localStorage.getItem('viewingHistory')).toBeNull();
    // Stored rows keep epoch seconds.
    const { viewingHistoryCollection } = await import('../localUserDataCollections');
    expect(viewingHistoryCollection.toArray.map((record) => record.viewedAt)).toEqual([
      1_700_000_000, 1_700_000_100,
    ]);
    expect(owner.readViewingHistory()).toHaveLength(2);
  });

  it('discards an unreadable legacy viewingHistory value', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    localStorage.setItem('viewingHistory', '{not valid json');
    owner = await loadFreshOwner();

    expect(owner.readViewingHistory()).toEqual([]);
    expect(localStorage.getItem('viewingHistory')).toBeNull();
    warn.mockRestore();
  });

  it('hides history in ghost mode without deleting it', () => {
    owner.recordSceneView({ sceneId: 'scene-1', positionSeconds: 0, durationSeconds: 60 });
    localStorage.setItem('sessionMode', 'ghost');

    expect(owner.readViewingHistory()).toEqual([]);
    expect(owner.recordSceneView({ sceneId: 'scene-2', positionSeconds: 0 })).toBe(false);

    localStorage.setItem('sessionMode', 'local');
    expect(owner.readViewingHistory().map((item) => item.id)).toEqual(['scene-1']);
  });

  it('keeps previously persisted history when the first write happens after a reload', async () => {
    owner.recordSceneView({ sceneId: 'scene-before-reload', positionSeconds: 0 });
    await flushPersistence();

    owner = await loadFreshOwner();
    owner.recordSceneView({ sceneId: 'scene-after-reload', positionSeconds: 0 });

    expect(owner.readViewingHistory().map((item) => item.id)).toEqual([
      'scene-before-reload',
      'scene-after-reload',
    ]);
  });

  it('exposes how many times each scene was played', () => {
    owner.recordSceneView({ sceneId: 'scene-1', positionSeconds: 0 });
    owner.recordSceneView({ sceneId: 'scene-1', positionSeconds: 0 });
    owner.recordSceneView({ sceneId: 'scene-2', positionSeconds: 0 });
    owner.recordSceneWatchProgress({ sceneId: 'scene-2', positionSeconds: 30 });

    const plays = Object.fromEntries(
      owner.readViewingHistory().map((item) => [item.id, item.playCount])
    );
    expect(plays).toEqual({ 'scene-1': 2, 'scene-2': 1 });
  });

  it('notifies listeners when history changes', () => {
    const listener = vi.fn();
    window.addEventListener(owner.VIEWING_HISTORY_UPDATED_EVENT, listener);

    owner.recordSceneWatchProgress({ sceneId: 'scene-1', positionSeconds: 12 });
    owner.clearViewingHistory();

    expect(listener).toHaveBeenCalledTimes(2);
    expect(owner.readViewingHistory()).toEqual([]);
    window.removeEventListener(owner.VIEWING_HISTORY_UPDATED_EVENT, listener);
  });
});
