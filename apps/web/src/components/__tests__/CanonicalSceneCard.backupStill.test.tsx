import React from 'react';
import { render, screen, cleanup, fireEvent } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import CanonicalSceneCard from '../CanonicalSceneCard';
import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    to,
    ...props
  }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
    to: string;
    params?: unknown;
    search?: unknown;
  }) => {
    delete props.params;
    delete props.search;
    return <a href={to} {...props} />;
  },
}));
vi.mock('../SceneCardPreview', () => ({
  useSceneCardPreview: () => ({ interactions: {}, preview: null }),
}));
vi.mock('../PolicyImage', () => ({
  default: ({
    allowed,
    ...props
  }: React.ImgHTMLAttributes<HTMLImageElement> & { allowed?: boolean }) =>
    allowed === false ? null : <img {...props} />,
}));
vi.mock('../../hooks/usePlaybackWarmIntent', () => ({
  usePlaybackWarmIntent: () => ({}),
}));

const cover = '/api/v1/libraries/lib-1/generated-assets/cover-1/content';
const backup = '/api/v1/libraries/lib-1/generated-assets/sprite-1/backup-still?v=abc123';

const scene = (fields: Partial<CanonicalSceneListItem>) =>
  ({
    id: '00000000-0000-4000-8000-000000000001',
    title: 'Scene',
    studios: [],
    performers: [],
    durationMs: 0,
    artworkState: 'missing',
    artworkUrl: '',
    ...fields,
  }) as unknown as CanonicalSceneListItem;

afterEach(() => {
  cleanup();
});

// While the server holds a scene's cover the card shows the
// backup still; without one, or once it fails, the placeholder; once the
// cover lands, the cover.
describe('CanonicalSceneCard backup still', () => {
  it('shows the backup still while the cover is held', () => {
    render(
      <CanonicalSceneCard scene={scene({ artworkWaiting: { backupUrl: backup } })} imagesAllowed />
    );
    const still = screen.getByRole('img', { name: 'Scene still' });
    expect(still).toHaveAttribute('src', backup);
    expect(still).toHaveAttribute('data-cover', 'backup');
  });

  it('shows the placeholder while held without a sprite', () => {
    render(
      <CanonicalSceneCard scene={scene({ artworkWaiting: { backupUrl: '' } })} imagesAllowed />
    );
    expect(screen.queryByRole('img', { name: /Scene (still|cover)/ })).toBeNull();
  });

  it('falls back to the placeholder when the backup still fails to load', () => {
    render(
      <CanonicalSceneCard scene={scene({ artworkWaiting: { backupUrl: backup } })} imagesAllowed />
    );
    fireEvent.error(screen.getByRole('img', { name: 'Scene still' }));
    expect(screen.queryByRole('img', { name: 'Scene still' })).toBeNull();
  });

  it('swaps in the cover once it lands', () => {
    const { rerender } = render(
      <CanonicalSceneCard scene={scene({ artworkWaiting: { backupUrl: backup } })} imagesAllowed />
    );
    rerender(
      <CanonicalSceneCard
        scene={scene({ artworkState: 'ready', artworkUrl: cover })}
        imagesAllowed
      />
    );
    const shown = screen.getByRole('img', { name: 'Scene cover' });
    expect(shown).toHaveAttribute('src', cover);
    expect(shown).toHaveAttribute('data-cover', 'cover');
  });
});
