import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  applyStashConnection,
  applyStashImport,
  planStashConnection,
  planStashImport,
} from '../stashImportApi';

const request = {
  deploymentKey: 'old-stash',
  archiveBase64: 'UEsDBA==',
  sourceRemap: { '/old/media': '00000000-0000-4000-8000-000000000001' },
  pathRemap: { '/old/media': '' },
};

describe('stashImportApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('previews before applying the same offline archive request', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const httpRequest = new Request(input, init);
      const isPlan = new URL(httpRequest.url).pathname.endsWith('/plan');
      return new Response(
        JSON.stringify(
          isPlan
            ? {
                sourceVersion: 'v0.31.1',
                digest: 'a'.repeat(64),
                creates: [],
                associations: [],
                remaps: [],
                ambiguities: [],
                exclusions: [],
                unsupported: [],
                snapshot: {},
              }
            : {
                applied: true,
                resumed: false,
                sceneCount: 1,
                entityCount: 2,
                imageCount: 0,
                galleryCount: 0,
                conflicts: [],
                missingBlobSha256: [],
                resolvedLocations: 1,
              }
        ),
        { headers: { 'Content-Type': 'application/json' } }
      );
    });
    vi.stubGlobal('fetch', fetchMock);

    await expect(planStashImport('library-1', request)).resolves.toMatchObject({
      sourceVersion: 'v0.31.1',
    });
    await expect(applyStashImport('library-1', request)).resolves.toMatchObject({
      applied: true,
      sceneCount: 1,
    });

    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(new URL((fetchMock.mock.calls[0][0] as Request).url).pathname).toBe(
      '/api/v1/libraries/library-1/stash-imports/plan'
    );
    expect(new URL((fetchMock.mock.calls[1][0] as Request).url).pathname).toBe(
      '/api/v1/libraries/library-1/stash-imports'
    );
  });

  it('keeps the connected catalog snapshot off the browser and applies only its exact digest', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const httpRequest = new Request(input, init);
      const isPlan = new URL(httpRequest.url).pathname.endsWith('/plan');
      return new Response(
        JSON.stringify(
          isPlan
            ? {
                sourceVersion: 'v0.31.1',
                digest: 'b'.repeat(64),
                creates: 12,
                associations: 9,
                remaps: 3,
                ambiguities: 1,
                exclusions: 2,
                unsupported: 0,
                pendingVerification: 0,
                exclusionGroups: [
                  {
                    kind: 'file',
                    reason: 'no explicit source/path remap',
                    count: 2,
                    examples: ['/old/media/a.mp4'],
                  },
                ],
              }
            : {
                applied: true,
                resumed: false,
                sceneCount: 4,
                entityCount: 8,
                imageCount: 0,
                galleryCount: 0,
                conflicts: [],
                missingBlobSha256: [],
                resolvedLocations: 3,
                metadataLookupCount: 0,
              }
        ),
        { headers: { 'Content-Type': 'application/json' } }
      );
    });
    vi.stubGlobal('fetch', fetchMock);
    const connectedRequest = {
      endpoint: 'https://stash.example.test',
      apiKey: 'secret',
      deploymentKey: 'old-stash',
      sourceRemap: request.sourceRemap,
      pathRemap: request.pathRemap,
    };

    const preview = await planStashConnection('library-1', connectedRequest);
    expect(preview).toMatchObject({ creates: 12, digest: 'b'.repeat(64) });
    expect(JSON.stringify(preview)).not.toContain('snapshot');
    await expect(
      applyStashConnection('library-1', {
        ...connectedRequest,
        expectedDigest: preview.digest,
      })
    ).resolves.toMatchObject({ applied: true, sceneCount: 4 });

    expect(new URL((fetchMock.mock.calls[1][0] as Request).url).pathname).toBe(
      '/api/v1/libraries/library-1/stash-imports/connection/apply'
    );
  });
});
