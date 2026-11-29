import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  listRecentAuthorizationEvents,
  readComponentHealth,
  readPluginRetirement,
} from '../operationsHealthApi';

describe('operationsHealthApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses the generated health and bounded redacted-audit contracts', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: 'ready',
            components: [
              { name: 'liveness', status: 'ready', required: true },
              { name: 'database', status: 'ready', required: true },
              { name: 'catalog', status: 'ready', required: true },
              { name: 'scanner', status: 'ready', required: true },
              { name: 'media_runtime', status: 'ready', required: true },
              { name: 'accelerators', status: 'disabled', required: false },
              { name: 'stash_adapter', status: 'disabled', required: false },
              { name: 'outbound_metadata', status: 'disabled', required: false },
            ],
          })
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            items: [
              {
                id: 'audit-1',
                actorKind: 'system',
                actorSubjectDigest: '',
                actorRole: 'system',
                action: 'catalog.import',
                outcome: 'succeeded',
                requestId: 'request-1',
                createdAt: 'now',
              },
            ],
            nextCursor: null,
          })
        )
      );
    vi.stubGlobal('fetch', fetchMock);

    await expect(readComponentHealth()).resolves.toMatchObject({ status: 'ready' });
    await expect(listRecentAuthorizationEvents()).resolves.toHaveLength(1);
    const auditRequest = fetchMock.mock.calls[1][0] as Request;
    expect(new URL(auditRequest.url).search).toBe('?limit=50');
  });

  it('reads the Stash-disabled retirement manifest through the generated system contract', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            legacyPluginRetirement: {
              version: '1',
              observedAt: '2026-08-12',
              stashRuntimeRequired: false,
              behaviors: [
                {
                  id: 'legacy-ui',
                  label: 'Legacy UI helpers',
                  observedPackages: ['CommunityScriptsUILibrary'],
                  disposition: 'retired',
                  replacement: 'Signed isolated extensions',
                  operationIds: ['listExtensions'],
                  verification: 'extension tests',
                },
              ],
            },
          }),
          { headers: { 'Content-Type': 'application/json' } }
        )
      )
    );

    await expect(readPluginRetirement()).resolves.toMatchObject({ stashRuntimeRequired: false });
  });
});
