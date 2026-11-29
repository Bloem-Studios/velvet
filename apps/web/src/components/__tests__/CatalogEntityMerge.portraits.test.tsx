import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, describe, expect, it, vi } from 'vitest';
import CatalogEntityMerge from '../CatalogEntityMerge';
import { useHistorySceneSummaries } from '../../modules/user-data/useHistorySceneSummaries';
import {
  checkCatalogEntityMerge,
  mergeCatalogEntities,
} from '../../platform/admin/catalogEntitiesApi';
import { VelvetSdkError } from '../../platform/velvet/sdkTransport';

vi.mock('../../app/context/ClientPolicyProvider', () => ({
  useScopedClientPolicy: () => ({ imagesAllowed: true }),
  useClientPolicy: () => ({ imagesAllowed: true }),
}));

const entity = (id: string, name: string, artworkUrl: string) => ({
  id,
  libraryId: 'library-1',
  kind: 'performer',
  name,
  description: '',
  sceneCount: 3,
  artworkState: artworkUrl ? 'ready' : 'missing',
  artworkUrl,
  parentId: null,
  createdAt: '',
  updatedAt: '',
});

vi.mock('../../platform/admin/catalogEntitiesApi', () => ({
  listCatalogEntities: vi.fn(async () => ({
    items: [
      entity('a', 'Annelise Moor', '/api/v1/generated-assets/a/content'),
      entity('b', 'Annelise Coven', ''),
    ],
  })),
  listCatalogEntityMerges: vi.fn(async () => []),
  mergeCatalogEntities: vi.fn(),
  unmergeCatalogEntity: vi.fn(),
  checkCatalogEntityMerge: vi.fn(async () => []),
}));

afterEach(() => vi.unstubAllGlobals());

it('refreshes a mounted history summary after a performer merge', async () => {
  const history = [{ id: 'viewed-scene', title: 'Saved scene', viewedAt: 1000 }];
  const HistoryPerformer = () => {
    const { summaries } = useHistorySceneSummaries(history);
    return <p>{summaries?.get('viewed-scene')?.performers[0]?.name}</p>;
  };
  let performer = entity('a', 'Annelise Moor', '');
  vi.mocked(mergeCatalogEntities).mockImplementationOnce(async () => {
    performer = entity('this', 'Annelise', '');
  });
  const fetchSummaries = vi.fn(async () =>
    Response.json({
      items: [
        { requestedId: 'viewed-scene', scene: { id: 'viewed-scene', performers: [performer] } },
      ],
    })
  );
  vi.stubGlobal('fetch', fetchSummaries);

  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })}
    >
      <CatalogEntityMerge
        libraryId="library-1"
        destinationId="this"
        destinationName="Annelise"
        kind="performer"
      />
      <HistoryPerformer />
    </QueryClientProvider>
  );

  expect(await screen.findByText('Annelise Moor')).toBeVisible();
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'angelina' } });
  fireEvent.click(await screen.findByRole('button', { name: /Annelise Moor/ }));
  const keep = screen.getByRole('button', { name: 'Keep Annelise' });
  await waitFor(() => expect(keep).toBeEnabled());
  fireEvent.click(keep);
  expect(await screen.findByText('Annelise', { selector: 'p' })).toBeVisible();
  expect(fetchSummaries).toHaveBeenCalledTimes(2);
});

describe('CatalogEntityMerge search results', () => {
  it("shows each match's portrait, or its initial when it has none", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <QueryClientProvider client={client}>
        <CatalogEntityMerge
          libraryId="library-1"
          destinationId="this"
          destinationName="Annelise"
          kind="performer"
        />
      </QueryClientProvider>
    );
    const search = container.querySelector('input');
    if (!search) throw new Error('no search field');
    fireEvent.change(search, { target: { value: 'angelina' } });
    expect(await screen.findByText('Annelise Moor', {}, { timeout: 2000 })).toBeTruthy();
    const portraits = container.querySelectorAll('ul img');
    expect(portraits).toHaveLength(1);
    expect(portraits[0].getAttribute('src')).toBe('/api/v1/generated-assets/a/content');
    expect(screen.getByText('Annelise Coven').previousElementSibling?.textContent).toBe('A');
  });

  it("says why two performers holding one provider's IDs are not merged", async () => {
    vi.mocked(mergeCatalogEntities).mockRejectedValueOnce(
      new VelvetSdkError('refused', 'performer_stashdb_identity_conflict', {
        status: 409,
        method: 'POST',
      })
    );
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <QueryClientProvider client={client}>
        <CatalogEntityMerge
          libraryId="library-1"
          destinationId="this"
          destinationName="Annelise"
          kind="performer"
        />
      </QueryClientProvider>
    );
    const search = container.querySelector('input');
    if (!search) throw new Error('no search field');
    fireEvent.change(search, { target: { value: 'angelina' } });
    fireEvent.click(await screen.findByText('Annelise Moor', {}, { timeout: 2000 }));
    const keep = screen.getByRole('button', { name: 'Keep Annelise' });
    await waitFor(() => expect(keep.hasAttribute('disabled')).toBe(false));
    fireEvent.click(keep);
    expect((await screen.findByRole('alert')).textContent).toContain('Velvet follows StashDB');
  });

  it('shows that StashDB lists two performers before the merge is confirmed', async () => {
    vi.mocked(checkCatalogEntityMerge).mockResolvedValueOnce([
      { externalId: 'b4246a54', name: 'Cleo Cove' },
      { externalId: '0f0f0f0f', name: 'Annelise Moor' },
    ]);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <QueryClientProvider client={client}>
        <CatalogEntityMerge
          libraryId="library-1"
          destinationId="this"
          destinationName="Annelise"
          kind="performer"
        />
      </QueryClientProvider>
    );
    const search = container.querySelector('input');
    if (!search) throw new Error('no search field');
    fireEvent.change(search, { target: { value: 'angelina' } });
    fireEvent.click(await screen.findByText('Annelise Moor', {}, { timeout: 2000 }));
    expect((await screen.findByRole('alert')).textContent).toContain(
      'StashDB lists these as different performers'
    );
    expect(screen.getByRole('link', { name: 'Cleo Cove' }).getAttribute('href')).toBe(
      'https://stashdb.org/performers/b4246a54'
    );
    expect(screen.getByRole('button', { name: 'Keep Annelise' }).hasAttribute('disabled')).toBe(
      true
    );
  });
});
