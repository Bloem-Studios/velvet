import { describe, expect, it, vi } from 'vitest';

const sdkListSceneMarkers = vi.fn();
vi.mock('../generated', () => ({
  listSceneMarkers: (...args: unknown[]) => sdkListSceneMarkers(...args),
}));

import { listSceneMarkers } from '../canonicalScenesSdk';

describe('scene marker pages', () => {
  it('returns every chapter across the server cursor', async () => {
    sdkListSceneMarkers
      .mockResolvedValueOnce({ data: { items: [{ id: 'first' }], nextCursor: 'next' } })
      .mockResolvedValueOnce({ data: { items: [{ id: 'second' }], nextCursor: null } });

    const page = await listSceneMarkers('scene-1');
    expect(page.items.map((item) => item.id)).toEqual(['first', 'second']);
    expect(sdkListSceneMarkers.mock.calls.map(([request]) => request.query)).toEqual([
      { limit: 200 },
      { limit: 200, cursor: 'next' },
    ]);
  });
});
