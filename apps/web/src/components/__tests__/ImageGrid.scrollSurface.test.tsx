import React, { useCallback, useState } from 'react';
import { act, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { AppScrollSurfaceProvider } from '../../app/context/AppScrollSurfaceProvider';
import ImageGrid from '../ImageGrid';

const images = Array.from({ length: 40 }, (_, index) => ({
  id: `image-${index + 1}`,
  title: `Image ${index + 1}`,
  paths: {
    thumbnail: `/image-${index + 1}-thumb.jpg`,
    image: `/image-${index + 1}.jpg`,
  },
}));

const ScrollSurfaceHarness = () => {
  const [scrollElement, setScrollElement] = useState<HTMLElement | null>(null);
  const setScrollElementRef = useCallback((element: HTMLElement | null) => {
    if (element) {
      element.getBoundingClientRect = () => new DOMRect(0, 0, 1024, 600);
      // The virtualizer sizes its scroll element from clientWidth/clientHeight.
      Object.defineProperty(element, 'clientWidth', { configurable: true, value: 1024 });
      Object.defineProperty(element, 'clientHeight', { configurable: true, value: 600 });
    }

    setScrollElement(element);
  }, []);

  return (
    <main ref={setScrollElementRef} data-testid="app-scroll-surface">
      <AppScrollSurfaceProvider scrollElement={scrollElement}>
        <ImageGrid images={images} className="grid grid-cols-1 gap-0" />
      </AppScrollSurfaceProvider>
    </main>
  );
};

describe('ImageGrid app scroll surface', () => {
  it('advances virtual rows when the app main element scrolls', async () => {
    const originalOffsetHeight = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      'offsetHeight'
    );
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get() {
        return this instanceof HTMLElement && this.hasAttribute('data-index') ? 280 : 600;
      },
    });

    try {
      render(<ScrollSurfaceHarness />);

      await screen.findByRole('button', { name: 'Open Image 1' });

      const scrollSurface = screen.getByTestId('app-scroll-surface');
      act(() => {
        scrollSurface.scrollTop = 4200;
        scrollSurface.dispatchEvent(new Event('scroll'));
      });

      await waitFor(() => {
        expect(screen.queryByRole('button', { name: 'Open Image 1' })).not.toBeInTheDocument();
      });
      expect(screen.getByRole('button', { name: 'Open Image 13' })).toBeInTheDocument();
    } finally {
      if (originalOffsetHeight) {
        Object.defineProperty(HTMLElement.prototype, 'offsetHeight', originalOffsetHeight);
      } else {
        delete (HTMLElement.prototype as Partial<HTMLElement>).offsetHeight;
      }
    }
  });
});
