// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { mergeSceneFilterWithWatchedHistoryExclusion } from '../sceneFilterUtils';

describe('sceneFilterUtils', () => {
  it('does not add watched history exclusions when watched scenes are visible', () => {
    expect(
      mergeSceneFilterWithWatchedHistoryExclusion({
        sceneFilter: { tags: { value: ['vr'], modifier: 'INCLUDES' } },
        watchedSceneIds: ['1', '2'],
        watchedSceneVisibility: 'show',
      })
    ).toEqual({ tags: { value: ['vr'], modifier: 'INCLUDES' } });
  });

  it('merges valid watched scene IDs into an existing scene filter', () => {
    expect(
      mergeSceneFilterWithWatchedHistoryExclusion({
        sceneFilter: { tags: { value: ['vr'], modifier: 'INCLUDES' } },
        watchedSceneIds: ['1', 'bad', '2', '2', '0'],
        watchedSceneVisibility: 'hide',
      })
    ).toEqual({
      tags: { value: ['vr'], modifier: 'INCLUDES' },
      AND: {
        id: { value: 1, modifier: 'NOT_EQUALS' },
        AND: {
          id: { value: 2, modifier: 'NOT_EQUALS' },
        },
      },
    });
  });

  it('returns undefined when hiding watched scenes but no valid watched IDs exist', () => {
    expect(
      mergeSceneFilterWithWatchedHistoryExclusion({
        watchedSceneIds: ['bad', '-1', '0'],
        watchedSceneVisibility: 'hide',
      })
    ).toBeUndefined();
  });
});
