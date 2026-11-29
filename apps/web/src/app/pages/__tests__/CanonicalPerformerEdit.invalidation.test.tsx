import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import CanonicalPerformerEdit from '../CanonicalPerformerEdit';
import { queryKeys } from '../../../platform/query/keys';
import { getCatalogEntity, updateCatalogEntity } from '../../../platform/admin/catalogEntitiesApi';

const metadataRefresh = vi.hoisted(() =>
  vi.fn<(props: Record<string, unknown>) => null>(() => null)
);

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ id: 'performer-1' }),
  useSearch: () => ({ library: 'library-1' }),
  useNavigate: () => vi.fn(),
  useBlocker: () => ({ status: 'idle' }),
}));

vi.mock('../../context/ClientPolicyProvider', () => ({
  useScopedClientPolicy: () => ({ imagesAllowed: true }),
}));

vi.mock('../../../platform/velvet/librarySelection', () => ({
  librariesQueryOptions: () => ({
    queryKey: ['velvet', 'libraries'],
    queryFn: () => Promise.resolve([{ id: 'library-1' }]),
  }),
  resolveLibraryId: (_libraries: unknown, preferred: string) => preferred,
}));

vi.mock('../../../components/CatalogEntityMerge', () => ({ default: () => null }));
vi.mock('../../../components/EntityMetadataRefresh', () => ({
  default: metadataRefresh,
  PerformerPhotoPicker: () => null,
}));

vi.mock('../../../platform/admin/catalogEntitiesApi', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  getCatalogEntity: vi.fn(() =>
    Promise.resolve({
      entity: { id: 'performer-1', kind: 'performer', name: 'Old Name', description: '' },
      externalAliases: [],
      metadataClaims: [],
    })
  ),
  updateCatalogEntity: vi.fn(),
}));

describe('CanonicalPerformerEdit invalidation', () => {
  it('refreshes the /performers directory and home rail after a rename', async () => {
    vi.mocked(updateCatalogEntity).mockResolvedValue({
      id: 'performer-1',
      kind: 'performer',
      name: 'New Name',
      description: '',
    } as never);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const directoryKey = queryKeys.entityDirectory('library-1', 'performer');
    const homeRailKey = queryKeys.homepagePerformers('created_at');
    client.setQueryData(directoryKey, []);
    client.setQueryData(homeRailKey, { entities: [] });

    render(
      <QueryClientProvider client={client}>
        <CanonicalPerformerEdit />
      </QueryClientProvider>
    );

    const name = await screen.findByDisplayValue('Old Name');
    fireEvent.change(name, { target: { value: 'New Name' } });
    fireEvent.submit(name.closest('form')!);

    await waitFor(() => expect(updateCatalogEntity).toHaveBeenCalled());
    await waitFor(() => expect(client.getQueryState(directoryKey)?.isInvalidated).toBe(true));
    expect(client.getQueryState(homeRailKey)?.isInvalidated).toBe(true);
  });

  // Provider ID details come beside the unchanged aliases.
  it('passes the provider ID details to the provider boxes', async () => {
    const details = [
      { namespace: 'stashdb', externalId: 'live-1', status: 'current', name: 'Clara Chapel' },
    ];
    vi.mocked(getCatalogEntity).mockResolvedValueOnce({
      entity: { id: 'performer-1', kind: 'performer', name: 'Old Name', description: '' },
      externalAliases: [{ namespace: 'stashdb', externalId: 'live-1' }],
      externalAliasDetails: details,
      externalAliasDetailsIncomplete: true,
      metadataClaims: [],
    } as never);
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <CanonicalPerformerEdit />
      </QueryClientProvider>
    );
    await screen.findByDisplayValue('Old Name');
    expect(metadataRefresh).toHaveBeenCalledWith(
      expect.objectContaining({
        externalAliases: [{ namespace: 'stashdb', externalId: 'live-1' }],
        externalAliasDetails: details,
        externalAliasDetailsIncomplete: true,
      }),
      undefined
    );
  });
});
