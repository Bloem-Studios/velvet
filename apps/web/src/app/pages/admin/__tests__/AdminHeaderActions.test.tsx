import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import AdminHeaderActions from '../AdminHeaderActions';

const api = vi.hoisted(() => ({
  listLibraries: vi.fn(),
  listLibraryScans: vi.fn(),
  startLibraryScan: vi.fn(),
  queueMetadataProviderRefresh: vi.fn(),
}));

vi.mock('../../../../platform/velvet/canonicalScenesSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../../platform/velvet/canonicalScenesSdk')>()),
  listVelvetLibraries: api.listLibraries,
}));
vi.mock('../../../../platform/admin/libraryScansApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../../platform/admin/libraryScansApi')>()),
  listLibraryScans: api.listLibraryScans,
  startLibraryScan: api.startLibraryScan,
}));
vi.mock('../../../../platform/admin/metadataApi', () => ({
  queueMetadataProviderRefresh: api.queueMetadataProviderRefresh,
}));

const library = {
  id: 'library-1',
  name: 'Main Library',
  createdAt: '2026-08-25T00:00:00Z',
  updatedAt: '2026-08-25T00:00:00Z',
};

const scanJob = {
  id: 'scan-1',
  libraryId: library.id,
  status: 'queued' as const,
  phase: 'queued' as const,
  observedFiles: 0,
  hashedFiles: 0,
  unchangedFiles: 0,
  missingFiles: 0,
  failedFiles: 0,
  bytesHashed: 0,
  sourceErrors: [],
  startedAt: null,
  completedAt: null,
  createdAt: library.createdAt,
  updatedAt: library.updatedAt,
};

const renderActions = (selectedLibraryId: string | null = library.id) =>
  render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
        })
      }
    >
      <AdminHeaderActions selectedLibraryId={selectedLibraryId} />
    </QueryClientProvider>
  );

describe('AdminHeaderActions', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.listLibraries.mockResolvedValue([library]);
    api.listLibraryScans.mockResolvedValue([]);
    api.startLibraryScan.mockResolvedValue(scanJob);
    api.queueMetadataProviderRefresh.mockImplementation(
      async (_libraryId: string, scope: 'metadata' | 'performer_galleries') => ({
        scope,
        providerCount: scope === 'metadata' ? 2 : 1,
      })
    );
  });

  it('starts the library scan from the persistent action bar', async () => {
    renderActions();
    const scanButton = await screen.findByRole('button', { name: 'Scan library' });
    await waitFor(() => expect(scanButton).toBeEnabled());
    fireEvent.click(scanButton);

    await waitFor(() => expect(api.startLibraryScan).toHaveBeenCalledWith(library.id, undefined));
    expect(await screen.findByRole('button', { name: 'Scanning…' })).toBeDisabled();
    expect(screen.queryByText('Main Library scan started.')).toBeNull();
  });

  it('queues explicit coalesced metadata and performer-gallery scopes', async () => {
    renderActions();

    const metadataButton = await screen.findByRole('button', { name: 'Refresh metadata' });
    await waitFor(() => expect(metadataButton).toBeEnabled());
    fireEvent.click(metadataButton);
    await waitFor(() =>
      expect(api.queueMetadataProviderRefresh).toHaveBeenCalledWith(library.id, 'metadata')
    );
    expect(await screen.findByText('Metadata refresh queued for 2 providers.')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Refresh performer galleries' }));
    await waitFor(() =>
      expect(api.queueMetadataProviderRefresh).toHaveBeenCalledWith(
        library.id,
        'performer_galleries'
      )
    );
    expect(
      await screen.findByText('Performer gallery refresh queued for 1 provider.')
    ).toBeTruthy();
  });

  it('targets the selected library instead of the first library', async () => {
    const secondLibrary = { ...library, id: 'library-2', name: 'Second Library' };
    api.listLibraries.mockResolvedValue([library, secondLibrary]);
    renderActions(secondLibrary.id);

    const scanButton = await screen.findByRole('button', { name: 'Scan library' });
    await waitFor(() => expect(scanButton).toBeEnabled());
    fireEvent.click(scanButton);

    await waitFor(() =>
      expect(api.startLibraryScan).toHaveBeenCalledWith(secondLibrary.id, undefined)
    );
  });

  it('keeps actionable errors visible when starting a scan fails', async () => {
    api.startLibraryScan.mockRejectedValueOnce(new Error('Server unavailable'));
    renderActions();
    const button = await screen.findByRole('button', { name: 'Scan library' });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    expect(
      await screen.findByText('The server action could not be completed. Try again.')
    ).toBeVisible();
  });
});
