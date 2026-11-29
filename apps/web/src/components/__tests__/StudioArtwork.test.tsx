import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import StudioArtwork from '../StudioArtwork';

// How a studio renders at each size: catches a missing plate
// behind a dark mark, a plate behind a light one, a monogram that is not
// decorative next to the name, and a letterboxed logo that loses its
// plate. Renders a few elements; well under a second.
describe('StudioArtwork', () => {
  it('sets a dark mark on the light plate, as a dark logo is', () => {
    render(
      <StudioArtwork
        studio={{ name: 'Dark', markUrl: '/mark.png', markTone: 'dark' }}
        size={24}
        allowed
        alt="Dark"
      />
    );
    const mark = screen.getByRole('img', { name: 'Dark' });
    expect(mark).toHaveAttribute('src', '/mark.png');
    expect(mark).toHaveAttribute('data-logo-backdrop', 'dark');
    expect(mark).toHaveClass('bg-pearl-200/90');
    expect(mark.parentElement).toHaveStyle({ width: '24px', height: '24px' });
  });

  it('shows a light mark as it is', () => {
    render(
      <StudioArtwork
        studio={{ name: 'Light', markUrl: '/mark.png', markTone: 'light' }}
        size={24}
        allowed
        alt="Light"
      />
    );
    const mark = screen.getByRole('img', { name: 'Light' });
    expect(mark).not.toHaveAttribute('data-logo-backdrop');
    expect(mark).not.toHaveClass('bg-pearl-200/90');
  });

  it('draws a decorative monogram in a chip without a mark', () => {
    const { container } = render(
      <StudioArtwork
        studio={{ name: 'Aida Winters', artworkUrl: '/logo.png', artworkState: 'ready' }}
        size={24}
        allowed
      />
    );
    const monogram = container.querySelector('[data-studio-artwork="monogram"]');
    expect(monogram).toHaveTextContent('AW');
    expect(monogram).toHaveAttribute('aria-hidden', 'true');
    expect(container.querySelector('img')).toBeNull();
  });

  it('names a standalone monogram', () => {
    render(<StudioArtwork studio={{ name: 'Brambles' }} size={32} alt="Brambles" />);
    expect(screen.getByRole('img', { name: 'Brambles' })).toHaveTextContent('B');
  });

  it('letterboxes the logo on a large tile, a dark one on its plate', () => {
    const { container } = render(
      <StudioArtwork
        studio={{
          name: 'Wide',
          artworkUrl: '/logo.png',
          artworkState: 'ready',
          artworkTone: 'dark',
        }}
        size={96}
        allowed
        alt="Wide"
      />
    );
    expect(container.querySelector('[data-studio-artwork="logo"]')).toHaveStyle({
      width: '96px',
      height: '96px',
    });
    const logo = screen.getByRole('img', { name: 'Wide' });
    expect(logo).toHaveAttribute('src', '/logo.png');
    expect(logo).toHaveAttribute('data-logo-backdrop', 'dark');
  });
});
