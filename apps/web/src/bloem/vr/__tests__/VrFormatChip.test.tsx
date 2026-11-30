import React from 'react';
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import CanonicalSceneCard from '../../../components/CanonicalSceneCard';
import type { CanonicalSceneListItem } from '../../../platform/velvet/canonicalScenesSdk';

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
vi.mock('../../../components/SceneCardPreview', () => ({
  useSceneCardPreview: () => ({ interactions: {}, preview: null }),
}));
vi.mock('../../../components/PolicyImage', () => ({ default: () => null }));
vi.mock('../../../hooks/usePlaybackWarmIntent', () => ({
  usePlaybackWarmIntent: () => ({}),
}));

const scene = (overrides: Partial<CanonicalSceneListItem>): CanonicalSceneListItem =>
  ({
    id: '00000000-0000-4000-8000-000000000001',
    title: 'Scene',
    studios: [],
    performers: [],
    durationMs: 0,
    isVr: true,
    ...overrides,
  }) as unknown as CanonicalSceneListItem;

const sbs180 = {
  cardRendition: { id: 'r1', qualityClass: '4k', projection: 'equirectangular_180' },
  projections: ['equirectangular_180'],
  presentationFormats: [
    { projection: 'equirectangular_180', stereoLayout: 'side_by_side', eyeOrder: 'left_right' },
  ],
};

const thumbnail = () => within(screen.getByRole('link', { name: 'Open Scene' }));

afterEach(cleanup);

describe('VR format chip on a scene card', () => {
  it('test_vr_card_shows_format_chip', () => {
    render(<CanonicalSceneCard scene={scene(sbs180)} imagesAllowed />);

    // Upstream's badge keeps the angle; the chip adds only the stereo layout.
    expect(thumbnail().getByRole('img', { name: 'VR 180°' })).toHaveTextContent('180°');
    const chip = thumbnail().getByRole('img', { name: 'VR format: 180° · SBS' });
    expect(chip).toHaveTextContent(/^SBS$/);
    expect(chip).toHaveAttribute('title', '180° · SBS');
  });

  it('names the fisheye lens beside the badge angle', () => {
    render(
      <CanonicalSceneCard
        scene={scene({
          cardRendition: { id: 'r1', qualityClass: '4k', projection: 'fisheye_200' },
          projections: ['fisheye_200'],
          presentationFormats: [
            { projection: 'fisheye_200', stereoLayout: 'side_by_side', eyeOrder: 'left_right' },
          ],
        })}
        imagesAllowed
      />
    );
    expect(thumbnail().getByRole('img', { name: 'VR 200°' })).toHaveTextContent('200°');
    expect(
      thumbnail().getByRole('img', { name: 'VR format: Fisheye 200° · SBS' })
    ).toHaveTextContent(/^Fisheye · SBS$/);
  });

  it('shows no chip when the badge already says it all, or for a flat scene', () => {
    const mono360 = scene({
      cardRendition: { id: 'r1', qualityClass: '4k', projection: 'equirectangular_360' },
      projections: ['equirectangular_360'],
      presentationFormats: [
        { projection: 'equirectangular_360', stereoLayout: 'mono', eyeOrder: 'left_right' },
      ],
    });
    const view = render(<CanonicalSceneCard scene={mono360} imagesAllowed />);
    expect(thumbnail().getByRole('img', { name: 'VR 360°' })).toBeInTheDocument();
    expect(thumbnail().queryByRole('img', { name: /^VR format/ })).toBeNull();

    // A flat scene never gets one, whatever its formats say.
    view.rerender(<CanonicalSceneCard scene={scene({ ...sbs180, isVr: false })} imagesAllowed />);
    expect(thumbnail().queryByRole('img', { name: /^VR/ })).toBeNull();
  });
});
