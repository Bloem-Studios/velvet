import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import OperationsHealthAdmin from '../OperationsHealthAdmin';

describe('OperationsHealthAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('shows component state, redacted audit correlation, and the safe backup boundary', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const path = new URL((input as Request).url).pathname;
        if (path === '/api/v1/health') {
          return new Response(
            JSON.stringify({
              status: 'ready',
              components: [
                { name: 'liveness', status: 'ready', required: true },
                { name: 'database', status: 'ready', required: true },
                { name: 'catalog', status: 'ready', required: true },
                { name: 'scanner', status: 'ready', required: true },
                { name: 'media_runtime', status: 'ready', required: true },
                { name: 'accelerators', status: 'not_configured', required: false },
                { name: 'stash_adapter', status: 'disabled', required: false },
                { name: 'outbound_metadata', status: 'disabled', required: false },
              ],
            })
          );
        }
        if (path === '/api/v1/system/info') {
          return new Response(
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
            })
          );
        }
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'audit-1',
                actorKind: 'oidc_user',
                actorSubjectDigest: 'redacted-digest',
                actorRole: 'admin',
                action: 'catalog.import',
                outcome: 'succeeded',
                requestId: 'request-1',
                createdAt: 'now',
              },
            ],
            nextCursor: null,
          })
        );
      })
    );
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <OperationsHealthAdmin />
      </QueryClientProvider>
    );
    expect(await screen.findByText(/catalog\.import/)).toBeTruthy();
    expect(screen.getByText('request-1')).toBeTruthy();
    expect(screen.getByText(/\/data\/backups/)).toBeTruthy();
    expect(await screen.findByText(/Signed isolated extensions/)).toBeTruthy();
    expect(screen.queryByText('redacted-digest')).toBeNull();
  });
});
