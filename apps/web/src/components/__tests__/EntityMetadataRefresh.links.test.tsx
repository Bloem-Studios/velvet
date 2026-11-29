import React from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import EntityMetadataRefresh from '../EntityMetadataRefresh';

afterEach(() => vi.restoreAllMocks());

it.each(['stashdb', 'stash-box:stashdb.org:scene'])(
  'shows saved links in namespace %s independently of an empty search-candidate list',
  async (namespace) => {
    const requests: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const path = new URL(input instanceof Request ? input.url : String(input), 'http://localhost')
        .pathname;
      requests.push(path);
      if (path.endsWith('/events')) return Response.json({ items: [] });
      if (path.endsWith('/runs') || path.endsWith('/jobs/search-job')) {
        const timestamp = '2026-09-19T00:00:00Z';
        return Response.json({
          id: 'search-job',
          libraryId: 'main',
          type: 'metadata_provider',
          idempotencyKey: 'search',
          parentJobId: '',
          status: 'succeeded',
          progress: { current: 1, total: 1, unit: 'entity' },
          attempt: 1,
          maxAttempts: 3,
          cancellationRequestedAt: null,
          result: null,
          error: { code: '', message: '' },
          startedAt: timestamp,
          completedAt: timestamp,
          createdAt: timestamp,
          updatedAt: timestamp,
          subtasks: [],
        });
      }
      if (path.endsWith('/metadata/providers'))
        return Response.json({
          items: [
            {
              id: 'provider-1',
              libraryId: 'main',
              key: 'stashdb',
              name: 'StashDB',
              version: '1',
              adapter: 'stash_box',
              contentProfile: 'adult',
              endpoint: 'https://metadata.example/graphql',
              allowedFields: ['title'],
              imageHosts: [],
              enabled: true,
              outboundEnabled: true,
              includeDrafts: false,
              includeFingerprints: true,
              secretConfigured: true,
              timeoutMs: 5000,
              maxRetries: 0,
              maxResultBytes: 65536,
              requestBudget: 25,
              autoGalleryPull: false,
              refreshIntervalHours: 24,
              retentionPolicy: 'permanent',
              termsAcceptedAt: null,
              attribution: '',
              createdAt: '2026-09-19T00:00:00Z',
              updatedAt: '2026-09-19T00:00:00Z',
            },
          ],
        });
      if (path.endsWith('/matches')) return Response.json({ items: [] });
      if (path.endsWith('/match-evidence'))
        return Response.json({ titleHints: [], studioHints: [], fingerprints: [] });
      return new Response(null, { status: 404 });
    });
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <EntityMetadataRefresh
          libraryId="main"
          entityId="scene-1"
          entityKind="scene"
          entityName="Saved scene"
          externalAliases={[{ namespace, externalId: 'saved-provider-id' }]}
        />
      </QueryClientProvider>
    );
    const provider = await screen.findByRole('group', { name: 'StashDB' });
    expect(await within(provider).findByText('Matched')).toBeVisible();
    expect(within(provider).getByText('saved-provider-id')).toBeInTheDocument();
    expect(within(provider).queryByRole('searchbox')).not.toBeInTheDocument();
    expect(within(provider).queryByText('No matches found.')).not.toBeInTheDocument();
    expect(requests.some((path) => path.endsWith('/runs'))).toBe(false);
    fireEvent.click(within(provider).getByRole('button', { name: 'Change match — StashDB' }));
    fireEvent.click(within(provider).getByRole('button', { name: 'Search StashDB' }));
    expect(
      await within(provider).findByText(
        'No additional matches found. Your saved link is unchanged.'
      )
    ).toBeVisible();
    expect(within(provider).getByText('Matched')).toBeVisible();
    expect(within(provider).getByText('saved-provider-id')).toBeVisible();
  }
);
