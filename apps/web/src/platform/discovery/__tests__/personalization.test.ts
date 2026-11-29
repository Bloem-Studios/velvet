import { describe, expect, it } from 'vitest';

import {
  getPersonalizationTransition,
  getRecommendationSessionMode,
  shouldShowContinueWatching,
} from '../personalization';

describe('personalization', () => {
  it('maps recommendation modes to session history modes', () => {
    expect(getRecommendationSessionMode('off')).toBe('ghost');
    expect(getRecommendationSessionMode('local')).toBe('local');
    expect(getRecommendationSessionMode('account')).toBe('local');
  });

  it('switching off only stops recording: it never asks for history to be deleted', () => {
    for (const previousMode of ['local', 'account'] as const) {
      for (const isAuthenticated of [true, false]) {
        expect(
          getPersonalizationTransition({ previousMode, nextMode: 'off', isAuthenticated })
        ).toEqual({
          sessionMode: 'ghost',
          moveBrowserHistoryToCore: false,
          moveBrowserFavoritesToCore: false,
        });
      }
    }
  });

  it('keeps saved data when account mode downgrades to local', () => {
    expect(
      getPersonalizationTransition({
        previousMode: 'account',
        nextMode: 'local',
        isAuthenticated: true,
      })
    ).toMatchObject({
      sessionMode: 'local',
      moveBrowserHistoryToCore: false,
    });
  });

  it('migrates local discovery data when local mode upgrades to account', () => {
    expect(
      getPersonalizationTransition({
        previousMode: 'local',
        nextMode: 'account',
        isAuthenticated: true,
      })
    ).toMatchObject({
      sessionMode: 'local',
      moveBrowserHistoryToCore: true,
      moveBrowserFavoritesToCore: true,
    });
  });

  it('only shows Continue Watching when personalization and history are active', () => {
    expect(
      shouldShowContinueWatching({
        recommendationMode: 'local',
        sessionMode: 'local',
        sceneCount: 1,
      })
    ).toBe(true);
    expect(
      shouldShowContinueWatching({
        recommendationMode: 'off',
        sessionMode: 'local',
        sceneCount: 1,
      })
    ).toBe(false);
    expect(
      shouldShowContinueWatching({
        recommendationMode: 'local',
        sessionMode: 'ghost',
        sceneCount: 1,
      })
    ).toBe(false);
  });
});
