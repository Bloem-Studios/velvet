import { beforeEach, describe, expect, it, vi } from 'vitest';
import { getPlaybackProgressClearedEventName } from '../../utils/playbackUtils';
import { createPlaybackProgressStore } from '../playbackProgressStore';

describe('playbackProgressStore', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('clears cached progress and notifies listeners when the cleared event fires', () => {
    const store = createPlaybackProgressStore(window);
    const listener = vi.fn();

    store.upsert({
      sceneId: 'scene-1',
      positionSeconds: 120,
      durationSeconds: 300,
      completed: false,
      updatedAt: 1,
    });

    const unsubscribe = store.subscribe(listener);

    window.dispatchEvent(new Event(getPlaybackProgressClearedEventName()));

    expect(store.getSceneProgress('scene-1')).toBeNull();
    expect(listener).toHaveBeenCalledTimes(1);

    unsubscribe();
    store.dispose();
  });

  it('stops reacting to the cleared event after dispose', () => {
    const store = createPlaybackProgressStore(window);
    const listener = vi.fn();

    store.subscribe(listener);
    store.dispose();

    window.dispatchEvent(new Event(getPlaybackProgressClearedEventName()));

    expect(listener).not.toHaveBeenCalled();
  });
});
