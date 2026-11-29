import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import ImageGrid from '../ImageGrid';

const createVirtualizer = vi.hoisted(() => () => ({
  getTotalSize: () => 900,
  getVirtualItems: () => [
    { index: 0, key: 'row-0', start: 0, size: 280 },
    { index: 2, key: 'row-2', start: 600, size: 280 },
  ],
  measureElement: vi.fn(),
}));

vi.mock('@tanstack/react-virtual', () => ({
  useVirtualizer: createVirtualizer,
  useWindowVirtualizer: createVirtualizer,
}));

describe('ImageGrid virtualization', () => {
  it('renders only visible virtualized image rows and keeps the image lightbox', () => {
    const images = Array.from({ length: 9 }, (_, index) => ({
      id: `image-${index + 1}`,
      title: `Image ${index + 1}`,
      paths: {
        thumbnail: `/image-${index + 1}-thumb.jpg`,
        image: `/image-${index + 1}.jpg`,
      },
      performers: index === 0 ? [{ id: 'performer-1', name: 'Performer One' }] : [],
      studio: null,
    }));

    render(
      <ImageGrid
        className="grid grid-cols-3 gap-4"
        images={images}
        hasMore={false}
        sentinelRef={vi.fn()}
        isAutoLoading={false}
      />
    );

    expect(screen.getByTestId('virtual-images-grid')).toBeInTheDocument();
    expect(screen.getAllByRole('img')).toHaveLength(6);
    expect(screen.getByRole('img', { name: 'Image 1' })).toHaveAttribute(
      'src',
      '/media/image-1-thumb.jpg'
    );
    expect(screen.getByText('Performer One')).toBeInTheDocument();
    expect(screen.queryByText('Image 4')).not.toBeInTheDocument();
    expect(screen.getByText('Image 7')).toBeInTheDocument();
    expect(screen.getByTestId('virtual-images-grid').querySelector('[data-index="0"]')).toHaveStyle(
      { paddingBottom: '16px' }
    );

    fireEvent.click(screen.getByRole('button', { name: 'Open Image 1' }));

    const dialog = screen.getByRole('dialog', { name: 'Image 1' });
    expect(within(dialog).getByRole('img', { name: 'Image 1' })).toHaveAttribute(
      'src',
      '/media/image-1.jpg'
    );
    expect(within(dialog).getByText('Performer One')).toBeInTheDocument();
  });
});
