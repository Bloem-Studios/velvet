import React from 'react';
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { AppScrollSurfaceProvider } from '../../context/AppScrollSurfaceProvider';
import {
  PersistentMiniPlayerProvider,
  usePersistentMiniPlayer,
} from '../../context/PersistentMiniPlayerProvider';
import { useScenePlayerScrollDock } from '../useScenePlayerScrollDock';

// An immersive or look-around (3D) view never docks; leaving it while the slot is scrolled away
// docks the playing player.

const callbacks: IntersectionObserverCallback[] = [];
class DrivenIntersectionObserver {
  constructor(callback: IntersectionObserverCallback) {
    callbacks.push(callback);
  }
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

const surface = document.createElement('main');
const slot = document.createElement('section');

const wrapper: React.FC<{ children: React.ReactNode }> = ({ children }) => (
  <PersistentMiniPlayerProvider>
    <AppScrollSurfaceProvider scrollElement={surface}>{children}</AppScrollSurfaceProvider>
  </PersistentMiniPlayerProvider>
);

describe('useScenePlayerScrollDock', () => {
  beforeEach(() => {
    callbacks.length = 0;
    vi.stubGlobal('IntersectionObserver', DrivenIntersectionObserver);
  });
  afterEach(() => vi.unstubAllGlobals());

  it('does not dock a 3D view, and docks once the view is flat again', () => {
    const { result, rerender } = renderHook(
      ({ canDock }) => ({
        dock: useScenePlayerScrollDock({ sceneId: 'scene-1', slot, canDock }),
        continuity: usePersistentMiniPlayer(),
      }),
      { wrapper, initialProps: { canDock: false } }
    );
    act(() =>
      result.current.continuity.activateSession({
        sceneId: 'scene-1',
        src: '',
        textTracks: [],
        currentTime: 12,
        isPlaying: true,
        dockCorner: 'bottom-right',
        suppressOverlayOnScene: true,
        heldByScenePage: true,
      })
    );
    act(() =>
      callbacks.at(-1)?.(
        [
          {
            target: slot,
            isIntersecting: false,
            intersectionRatio: 0,
          } as IntersectionObserverEntry,
        ],
        {} as IntersectionObserver
      )
    );
    expect(result.current.dock.docked).toBe(false);

    rerender({ canDock: true });
    expect(result.current.dock.docked).toBe(true);

    rerender({ canDock: false });
    expect(result.current.dock.docked).toBe(false);
  });
});
