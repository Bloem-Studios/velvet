import { afterEach, describe, expect, it, vi } from 'vitest';

import { exportCatalog, importCatalog } from '../catalogTransferApi';

describe('catalogTransferApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('previews a portable import before applying it', async () => {
    const snapshot = {
      manifest: {
        schemaVersion: '1',
        exportedAt: 'now',
        libraryId: 'library-1',
        digest: 'a'.repeat(64),
      },
      blobs: [],
      sources: [],
      locations: [],
      scenes: [],
      entities: [],
      relationships: [],
      groupMemberships: [],
      markers: [],
      dedupeDecisions: [],
      images: { schemaVersion: '1', images: [], galleries: [] },
      userReferences: [],
      generatedAssets: [],
    };
    const result = {
      applied: false,
      resumed: false,
      sceneCount: 0,
      entityCount: 0,
      imageCount: 0,
      galleryCount: 0,
      conflicts: [],
      missingBlobSha256: [],
      resolvedLocations: 0,
      metadataLookupCount: 0,
    };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify(snapshot), { headers: { 'Content-Type': 'application/json' } })
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify(result), {
          headers: { 'Content-Type': 'application/json', 'X-Request-ID': 'request-1' },
        })
      );
    vi.stubGlobal('fetch', fetchMock);

    await expect(exportCatalog('library-1')).resolves.toEqual(snapshot);
    await expect(
      importCatalog(
        'library-1',
        snapshot as never,
        true,
        { 'source-old': 'source-new' },
        { 'old/path': 'new/path' },
        true
      )
    ).resolves.toEqual({ result, requestId: 'request-1' });
    const request = fetchMock.mock.calls[1][0] as Request;
    expect(request.method).toBe('POST');
    await expect(request.json()).resolves.toMatchObject({
      dryRun: true,
      sourceRemap: { 'source-old': 'source-new' },
      pathRemap: { 'old/path': 'new/path' },
      enrichMissingProviderAliases: true,
    });
  });
});
