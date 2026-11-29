import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import StudioArtworkPicker from '../StudioArtworkPicker';
import {
  getCatalogArtwork,
  rejectStudioMarkCrop,
  undoStudioMarkCropRejection,
  type CatalogArtwork,
} from '../../platform/velvet/generatedAssetsSdk';

vi.mock('../../platform/velvet/generatedAssetsSdk', () => ({
  getCatalogArtwork: vi.fn(),
  selectCatalogArtwork: vi.fn(),
  rejectStudioMarkCrop: vi.fn(),
  undoStudioMarkCropRejection: vi.fn(),
}));

const studioMark = (overrides: Partial<CatalogArtwork>): CatalogArtwork => ({
  libraryId: 'library-1',
  targetKind: 'studio',
  targetId: 'studio-1',
  role: 'mark',
  assetId: 'asset-cut',
  recipeVersion: 'derived-studio-mark-v1',
  status: 'ready',
  url: '/cut.png',
  createdAt: null,
  updatedAt: null,
  candidates: [
    {
      assetId: 'asset-cut',
      source: 'derived',
      status: 'ready',
      url: '/cut.png',
      width: 500,
      height: 100,
      selected: true,
    },
  ],
  ...overrides,
});

const renderMarkPicker = () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <StudioArtworkPicker
        libraryId="library-1"
        studioId="studio-1"
        role="mark"
        studio={{ name: 'Aida Winters', artworkUrl: '/logo.png', artworkState: 'ready' }}
        imagesAllowed
      />
    </QueryClientProvider>
  );
};

// The studio editor's mark section: catches a reject control
// shown for a provider's own square image, a rejection whose status or undo
// is missing, and previews that keep showing a rejected cut. Mocked SDK, one
// small render each; well under a second.
describe('StudioArtworkPicker mark section', () => {
  beforeEach(() => {
    vi.mocked(getCatalogArtwork).mockReset();
    vi.mocked(rejectStudioMarkCrop).mockReset();
    vi.mocked(undoStudioMarkCropRejection).mockReset();
  });

  it('offers to reject a cut emblem, then shows the rejection and its undo', async () => {
    vi.mocked(getCatalogArtwork).mockResolvedValue(studioMark({}));
    vi.mocked(rejectStudioMarkCrop).mockResolvedValue(
      studioMark({
        assetId: '',
        recipeVersion: '',
        status: 'missing',
        url: '',
        candidates: [],
        cropRejected: true,
      })
    );
    vi.mocked(undoStudioMarkCropRejection).mockResolvedValue(
      studioMark({ assetId: '', recipeVersion: '', status: 'missing', url: '', candidates: [] })
    );
    const { container } = renderMarkPicker();

    expect(
      await screen.findByText("This mark was cut automatically from the studio's logo.")
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Cut from logo/ })).toBeInTheDocument();
    expect(container.querySelector('[data-studio-artwork="mark"] img')).toHaveAttribute(
      'src',
      '/cut.png'
    );

    fireEvent.click(screen.getByRole('button', { name: 'Reject cut' }));
    await waitFor(() => expect(rejectStudioMarkCrop).toHaveBeenCalledWith('library-1', 'studio-1'));
    expect(
      await screen.findByText(
        "Cut emblem rejected. No emblem will be cut from this studio's logo until you undo this."
      )
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Reject cut' })).toBeNull();
    // The chip falls back to the monogram, the tile to the letterboxed logo.
    expect(container.querySelector('[data-studio-artwork="monogram"]')).toHaveTextContent('AW');
    expect(container.querySelector('[data-studio-artwork="logo"] img')).toHaveAttribute(
      'src',
      '/logo.png'
    );

    fireEvent.click(screen.getByRole('button', { name: 'Undo rejection' }));
    await waitFor(() =>
      expect(undoStudioMarkCropRejection).toHaveBeenCalledWith('library-1', 'studio-1')
    );
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Undo rejection' })).toBeNull()
    );
  });

  it("shows no reject control for a provider's own square image", async () => {
    vi.mocked(getCatalogArtwork).mockResolvedValue(
      studioMark({
        recipeVersion: 'provider-studio-mark-v1',
        candidates: [
          {
            assetId: 'asset-cut',
            source: 'stashdb',
            status: 'ready',
            url: '/cut.png',
            width: 400,
            height: 400,
            selected: true,
          },
        ],
      })
    );
    renderMarkPicker();
    expect(await screen.findByRole('button', { name: /stashdb/ })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Reject cut' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Undo rejection' })).toBeNull();
  });
});
