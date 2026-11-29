// @vitest-environment node
import { beforeEach, describe, expect, it } from 'vitest';

import { resolveSavedCanonicalContinuation, saveCanonicalContinuation } from '../continuationStore';

describe('canonical continuation storage', () => {
  beforeEach(() => sessionStorage.clear());

  it('preserves canonical order while explicitly skipping unavailable and deleted items', () => {
    saveCanonicalContinuation(
      [
        { canonicalSceneId: 'one', availability: 'available' },
        { canonicalSceneId: 'two', availability: 'unavailable' },
        { canonicalSceneId: 'three', availability: 'deleted' },
        { canonicalSceneId: 'four', availability: 'available' },
      ],
      'one'
    );

    expect(resolveSavedCanonicalContinuation('one', 'next')).toEqual({
      kind: 'ready',
      canonicalSceneId: 'four',
      skipped: [
        { canonicalSceneId: 'two', availability: 'unavailable' },
        { canonicalSceneId: 'three', availability: 'deleted' },
      ],
    });
  });

  it('keeps the complete maximum-sized playlist available across repeated navigation', () => {
    const items = Array.from({ length: 1_000 }, (_, index) => ({
      canonicalSceneId: `scene-${index}`,
      availability: 'available' as const,
    }));

    saveCanonicalContinuation(items, 'scene-750');

    expect(resolveSavedCanonicalContinuation('scene-998', 'next')).toEqual({
      kind: 'ready',
      canonicalSceneId: 'scene-999',
      skipped: [],
    });
    expect(resolveSavedCanonicalContinuation('scene-750', 'previous')).toEqual({
      kind: 'ready',
      canonicalSceneId: 'scene-749',
      skipped: [],
    });
  });
});
