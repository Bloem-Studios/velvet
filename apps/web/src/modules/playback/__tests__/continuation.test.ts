// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { resolveCanonicalContinuation } from '../continuation';

describe('canonical query and playlist continuation', () => {
  const items = [
    { canonicalSceneId: 'scene-1', availability: 'available' as const },
    { canonicalSceneId: 'scene-2', availability: 'deleted' as const },
    { canonicalSceneId: 'scene-3', availability: 'unavailable' as const },
    { canonicalSceneId: 'scene-4', availability: 'available' as const },
  ];

  it('preserves canonical identity and reports skipped unavailable/deleted items', () => {
    expect(resolveCanonicalContinuation(items, 'scene-1', 'next')).toEqual({
      kind: 'ready',
      canonicalSceneId: 'scene-4',
      skipped: [
        { canonicalSceneId: 'scene-2', availability: 'deleted' },
        { canonicalSceneId: 'scene-3', availability: 'unavailable' },
      ],
    });
  });

  it('has deterministic previous and terminal behavior', () => {
    expect(resolveCanonicalContinuation(items, 'scene-4', 'previous').canonicalSceneId).toBe(
      'scene-1'
    );
    expect(resolveCanonicalContinuation(items, 'scene-1', 'previous')).toEqual({
      kind: 'end',
      skipped: [],
    });
  });
});
