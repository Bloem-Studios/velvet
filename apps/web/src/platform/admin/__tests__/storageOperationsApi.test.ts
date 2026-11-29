import { afterEach, describe, expect, it, vi } from 'vitest';

import { listStorageFiles, runStorageAction } from '../storageOperationsApi';

describe('storageOperationsApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses generated bounded inventory and explicit confirmation contracts', async () => {
    const operation = {
      id: 'operation-1',
      libraryId: 'library-1',
      sourceId: 'source-1',
      locationId: 'location-1',
      blobId: 'blob-1',
      action: 'trash',
      status: 'completed',
      createdAt: 'now',
      updatedAt: 'now',
    };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ items: [], targets: [], total: 0, nextCursor: null }), {
          headers: { 'Content-Type': 'application/json' },
        })
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify(operation), {
          headers: { 'Content-Type': 'application/json' },
        })
      );
    vi.stubGlobal('fetch', fetchMock);

    await expect(listStorageFiles('library-1')).resolves.toMatchObject({ total: 0 });
    await expect(runStorageAction('library-1', 'location-1', 'trash')).resolves.toEqual(operation);

    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(new URL(requests[0].url).search).toBe('?limit=50');
    expect(requests[1].method).toBe('POST');
    await expect(requests[1].json()).resolves.toEqual({ confirmation: 'TRASH_MEDIA' });
  });
});
