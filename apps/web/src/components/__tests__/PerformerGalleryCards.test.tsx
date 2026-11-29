import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import PerformerGalleryCards from '../PerformerGalleryCards';
import type { CatalogGallery, CatalogImage } from '../../platform/velvet/imageGallerySdk';

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    search,
    ...props
  }: React.PropsWithChildren<{ search: Record<string, string> }>) => (
    <a {...props} href={`/galleries?${new URLSearchParams(search)}`}>
      {children}
    </a>
  ),
}));
vi.mock('../PolicyImage', () => ({
  default: ({ src, allowed }: { src: string; allowed: boolean }) => (
    <img src={allowed ? src : undefined} alt="" />
  ),
}));

const gallery = (id: string, namespace: string, name: string): CatalogGallery => ({
  id,
  libraryId: 'library-1',
  identityNamespace: namespace,
  identityKey: id,
  name,
  description: '',
  originDigest: 'a'.repeat(64),
  kind: 'manual',
  coverImageId: '',
  itemCount: 3,
  chapterCount: 0,
  chapters: [],
  items: [],
  artwork: { id: '', status: 'missing', url: '' },
  relationships: [],
  scenes: [],
  relationshipEvidence: [],
  createdAt: '',
  updatedAt: '',
});

it('filters one album grid by source and carries the active filter through album navigation', () => {
  const albums = [
    gallery('local', 'velvet', 'Local collection'),
    gallery('stash', 'stashdb:gallery', 'Portrait set'),
    gallery('babe', 'babepedia:gallery', 'Profile photos'),
    gallery('babe-album', 'babepedia:gallery', 'Magazine photos'),
  ];
  const { unmount } = render(
    <PerformerGalleryCards
      libraryId="library-1"
      performerId="performer-1"
      imagesAllowed
      galleries={albums}
    />
  );
  const source = screen.getByRole('combobox', { name: 'Source' });
  expect(source).toHaveValue('all');
  expect(screen.getByRole('option', { name: 'All sources (4)' })).toBeInTheDocument();
  expect(screen.getAllByRole('link')).toHaveLength(4);
  expect(screen.getByRole('link', { name: 'Open Profile photos' })).toHaveAttribute(
    'href',
    '/galleries?gallery=babe&library=library-1&performer=performer-1&source=all'
  );
  fireEvent.change(source, { target: { value: 'babepedia:gallery' } });
  expect(screen.getAllByRole('link')).toHaveLength(2);
  expect(screen.queryByRole('link', { name: 'Open Portrait set' })).not.toBeInTheDocument();
  expect(screen.getByRole('link', { name: 'Open Profile photos' })).toHaveAttribute(
    'href',
    '/galleries?gallery=babe&library=library-1&performer=performer-1&source=babepedia%3Agallery'
  );
  fireEvent.change(source, { target: { value: 'all' } });
  expect(screen.getAllByRole('link')).toHaveLength(4);
  unmount();
  render(
    <PerformerGalleryCards
      libraryId="library-1"
      imagesAllowed
      galleries={albums}
      initialSource="babepedia:gallery"
    />
  );
  expect(screen.getByRole('combobox', { name: 'Source' })).toHaveValue('babepedia:gallery');
  expect(screen.getAllByRole('link')).toHaveLength(2);
});

it('keeps a rebuilding performer album visible without downloading its original cover', () => {
  const cover: CatalogImage = {
    id: 'cover',
    libraryId: 'library-1',
    blobId: 'blob',
    blobSha256: 'a'.repeat(64),
    identityNamespace: 'velvet',
    identityKey: 'cover',
    title: 'Cover',
    description: '',
    capturedAt: null,
    width: 800,
    height: 1200,
    assets: {
      original: { id: 'original', status: 'ready', url: '/original' },
      thumbnail: { id: 'thumbnail', status: 'running', url: '' },
      clip: { id: '', status: 'missing', url: '' },
    },
    artwork: { id: '', status: 'missing', url: '' },
    relationships: [],
    relationshipEvidence: [],
    createdAt: '',
    updatedAt: '',
  };
  const album = {
    ...gallery('babe', 'babepedia:gallery', 'Profile photos'),
    coverImageId: cover.id,
    items: [{ image: cover, position: 0, chapterIndex: null }],
  };
  const { rerender } = render(
    <PerformerGalleryCards galleries={[album]} libraryId="library-1" imagesAllowed />
  );
  const link = screen.getByRole('link', { name: 'Open Profile photos' });
  expect(link).toBeVisible();
  expect(link.querySelector('img')).toBeNull();

  rerender(
    <PerformerGalleryCards
      galleries={[
        {
          ...album,
          items: [
            {
              ...album.items[0],
              image: {
                ...cover,
                artwork: { id: 'selected', status: 'ready', url: '/selected-cover' },
              },
            },
          ],
        },
      ]}
      libraryId="library-1"
      imagesAllowed
    />
  );
  expect(link.querySelector('img')).toHaveAttribute('src', '/selected-cover');
  rerender(
    <PerformerGalleryCards galleries={[album]} libraryId="library-1" imagesAllowed={false} />
  );
  expect(link).toBeVisible();
  expect(link.querySelector('img')).toBeNull();
});
