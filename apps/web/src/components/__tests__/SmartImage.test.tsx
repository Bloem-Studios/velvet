import React from 'react';
import { render, screen, fireEvent, act } from '@testing-library/react';
import SmartImage from '../SmartImage';

// ─── Helper ────────────────────────────────────────────────────

function renderImage(props: Partial<React.ComponentProps<typeof SmartImage>> = {}) {
  return render(<SmartImage alt="img" {...props} />);
}

// ─── Retry sequence with timestamp in initial src ───────────────

describe('SmartImage — retry sequence when src has ?t= timestamp', () => {
  it('renders an img element with the provided src on initial mount', () => {
    renderImage({ src: '/media/scene/1/screenshot?t=123' });
    const img = screen.getByAltText('img') as HTMLImageElement;
    expect(img.src).toContain('/media/scene/1/screenshot?t=123');
  });

  it('first error drops the timestamp query param', () => {
    renderImage({ src: '/media/scene/1/screenshot?t=123' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img);
    expect(img.src).toContain('/media/scene/1/screenshot');
    expect(img.src).not.toContain('t=');
    expect(img.src).not.toContain('bust=');
  });

  it('second error appends a cache-bust parameter', () => {
    renderImage({ src: '/media/scene/1/screenshot?t=123' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img);
    const strippedBase = img.src.split('?')[0];

    fireEvent.error(img);
    expect(img.src).toContain('bust=');
    expect(img.src).toContain(strippedBase);
  });

  it('third error falls back to the placeholder', () => {
    renderImage({ src: '/media/scene/1/screenshot?t=123' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img);
    fireEvent.error(img);
    fireEvent.error(img);
    expect(img.src).toContain('/placeholder.svg');
  });
});

// ─── Retry sequence when src has no timestamp ──────────────────

describe('SmartImage — retry sequence when src has no ?t= param', () => {
  it('first error with no timestamp bypasses the strip-timestamp step and falls back to placeholder immediately', () => {
    // When attempt===0 and the URL has no ?t=, neither retry branch matches,
    // so the component jumps straight to the placeholder fallback.
    renderImage({ src: '/media/scene/1/screenshot.jpg' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img);
    expect(img.src).toContain('/placeholder.svg');
    expect(img.src).not.toContain('bust=');
  });

  it('firing error again after the placeholder is set does not change src (loop prevention)', () => {
    renderImage({ src: '/media/scene/1/screenshot.jpg' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img); // -> placeholder
    const placeholderSrc = img.src;
    fireEvent.error(img); // should be a no-op
    expect(img.src).toBe(placeholderSrc);
  });
});

// ─── Custom placeholderSrc prop ────────────────────────────────

describe('SmartImage — custom placeholderSrc', () => {
  it('uses the custom placeholderSrc on the fallback step with a no-timestamp src', () => {
    // No ?t= → first error falls straight to the placeholder branch
    renderImage({ src: '/media/img.jpg', placeholderSrc: '/custom-fallback.png' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img); // -> custom placeholder (no ?t= so jumps straight here)
    expect(img.src).toContain('/custom-fallback.png');
    expect(img.src).not.toContain('/placeholder.svg');
  });

  it('uses the custom placeholderSrc on the third retry step when src has ?t=', () => {
    renderImage({ src: '/media/img.jpg?t=1', placeholderSrc: '/custom-fallback.png' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img); // -> strips timestamp
    fireEvent.error(img); // -> cache-bust
    fireEvent.error(img); // -> custom placeholder
    expect(img.src).toContain('/custom-fallback.png');
    expect(img.src).not.toContain('/placeholder.svg');
  });
});

// ─── src change resets retry state ────────────────────────────

describe('SmartImage — src prop change resets retry state', () => {
  it('resets to attempt 0 and shows the new src when src prop changes', () => {
    const { rerender } = renderImage({ src: '/media/first.jpg?t=1' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    // Trigger one retry so attempt moves to 1
    fireEvent.error(img);
    expect(img.src).not.toContain('t=');

    // Change the src prop
    act(() => {
      rerender(<SmartImage alt="img" src="/media/second.jpg?t=2" />);
    });

    // Should now show the new src with its timestamp
    expect(img.src).toContain('/media/second.jpg');
    expect(img.src).toContain('t=2');
  });
});

// ─── undefined / missing src ───────────────────────────────────

describe('SmartImage — undefined src', () => {
  it('renders without crashing when src is undefined', () => {
    renderImage({ src: undefined });
    const img = screen.getByAltText('img') as HTMLImageElement;
    // src attribute may be empty or point to origin — just confirm img is in the DOM
    expect(img).toBeTruthy();
  });
});

// ─── Rendered HTML attributes ─────────────────────────────────

describe('SmartImage — rendered HTML attributes', () => {
  it('forwards className to the img element', () => {
    renderImage({ src: '/media/img.jpg', className: 'scene-thumb' });
    expect(screen.getByAltText('img')).toHaveClass('scene-thumb');
  });

  it('applies lazy loading by default', () => {
    renderImage({ src: '/media/img.jpg' });
    const img = screen.getByAltText('img');
    // jsdom does not reflect the loading IDL — check the HTML attribute directly
    expect(img.getAttribute('loading')).toBe('lazy');
  });

  it('allows overriding the loading attribute to eager', () => {
    renderImage({ src: '/media/img.jpg', loading: 'eager' });
    const img = screen.getByAltText('img');
    expect(img.getAttribute('loading')).toBe('eager');
  });

  it('sets decoding to async by default', () => {
    renderImage({ src: '/media/img.jpg' });
    const img = screen.getByAltText('img');
    // jsdom does not reflect decoding IDL — check HTML attribute
    expect(img.getAttribute('decoding')).toBe('async');
  });

  it('sets referrerPolicy to no-referrer by default', () => {
    renderImage({ src: '/media/img.jpg' });
    const img = screen.getByAltText('img');
    // jsdom does not reflect referrerPolicy IDL — check HTML attribute
    expect(img.getAttribute('referrerpolicy')).toBe('no-referrer');
  });

  it('renders the alt text', () => {
    render(<SmartImage alt="scene thumbnail" src="/media/img.jpg" />);
    expect(screen.getByAltText('scene thumbnail')).toBeTruthy();
  });
});

// ─── Placeholder does not cycle infinitely ─────────────────────

describe('SmartImage — placeholder loop prevention', () => {
  it('does not change src further once the placeholder is set', () => {
    renderImage({ src: '/media/scene/1/screenshot?t=123' });
    const img = screen.getByAltText('img') as HTMLImageElement;

    fireEvent.error(img); // -> no timestamp
    fireEvent.error(img); // -> cache-bust
    fireEvent.error(img); // -> placeholder
    const placeholderSrc = img.src;

    // Firing error again on the placeholder should not change src
    fireEvent.error(img);
    expect(img.src).toBe(placeholderSrc);
  });
});
