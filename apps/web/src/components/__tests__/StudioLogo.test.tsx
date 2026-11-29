import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import StudioLogo from '../StudioLogo';

describe('StudioLogo', () => {
  it('sets only a dark logo on the light plate', () => {
    render(
      <StudioLogo
        src="/dark.png"
        tone="dark"
        allowed
        alt="Dark"
        className="h-full w-full object-contain"
      />
    );
    const dark = screen.getByRole('img', { name: 'Dark' });
    expect(dark).toHaveAttribute('data-logo-backdrop', 'dark');
    // The plate hugs the logo: no fill sizing that would plate the letterbox.
    expect(dark).toHaveClass(
      'max-h-full',
      'max-w-full',
      'object-contain',
      'rounded-md',
      'bg-pearl-200/90'
    );
    expect(dark).not.toHaveClass('h-full', 'w-full');
  });

  it.each([
    ['light' as const, 'Light'],
    ['mixed' as const, 'Mixed'],
    [undefined, 'Unflagged'],
  ])('shows a %s logo exactly as before', (tone, name) => {
    render(
      <StudioLogo
        src="/logo.png"
        tone={tone}
        allowed
        alt={name}
        className="h-full w-full object-contain"
      />
    );
    const logo = screen.getByRole('img', { name });
    expect(logo).not.toHaveAttribute('data-logo-backdrop');
    expect(logo).toHaveAttribute('class', 'h-full w-full object-contain');
  });

  it('withholds the source when images are not allowed', () => {
    render(<StudioLogo src="/dark.png" tone="dark" allowed={false} alt="Hidden" className="" />);
    expect(screen.getByRole('img', { name: 'Hidden' })).not.toHaveAttribute('src');
  });
});
