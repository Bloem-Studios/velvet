import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import Images from '../Images';
import { listCatalogImages, updateCatalogImage } from '../../../platform/velvet/imageGallerySdk';

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: { authDisabled: true } }),
}));
vi.mock('../../../platform/velvet/canonicalScenesSdk', () => ({
  listVelvetLibraries: vi.fn(async () => [{ id: 'library-1', name: 'Main library' }]),
}));
vi.mock('../../../platform/velvet/imageGallerySdk', () => ({
  listCatalogImages: vi.fn(),
  bulkUpdateCatalogImages: vi.fn(async () => undefined),
  updateCatalogImage: vi.fn(async () => image),
  createCatalogImage: vi.fn(),
  deleteCatalogImage: vi.fn(async () => undefined),
}));

const image = {
  id: 'image-1',
  libraryId: 'library-1',
  blobId: 'blob-1',
  blobSha256: 'a'.repeat(64),
  identityNamespace: 'velvet-sha256',
  identityKey: 'a'.repeat(64),
  title: 'First image',
  description: '',
  capturedAt: null,
  width: 1920,
  height: 1080,
  assets: {
    original: { id: 'original-1', status: 'ready' as const, url: '/api/original-1' },
    thumbnail: { id: 'thumb-1', status: 'ready' as const, url: '/api/thumb-1' },
    clip: { id: '', status: 'missing' as const, url: '' },
  },
  artwork: { id: '', status: 'missing' as const, url: '' },
  relationships: [],
  relationshipEvidence: [],
  createdAt: '2026-08-11T00:00:00Z',
  updatedAt: '2026-08-11T00:00:00Z',
};

const renderImages = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <TanStackRouterTestProvider initialEntries={['/images']}>
        <Images />
      </TanStackRouterTestProvider>
    </QueryClientProvider>
  );
};

describe('Images page', () => {
  beforeEach(() => {
    vi.mocked(listCatalogImages).mockResolvedValue({ items: [image], nextCursor: null });
  });

  it('browses the Velvet catalog and applies a reviewed image edit', async () => {
    renderImages();

    const imageButton = await screen.findByRole('button', { name: 'Open First image' });
    expect(imageButton.querySelector('img')?.getAttribute('src')).toBe('/api/thumb-1');
    expect(listCatalogImages).toHaveBeenCalledWith('library-1', null, expect.any(AbortSignal));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select First image' }));
    fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'Curated' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save selected' }));
    await waitFor(() =>
      expect(updateCatalogImage).toHaveBeenCalledWith('library-1', 'image-1', {
        title: 'First image',
        description: 'Curated',
        capturedAt: null,
        relationshipIds: [],
      })
    );
  });
});
