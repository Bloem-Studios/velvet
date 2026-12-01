import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { AppScrollSurfaceContext } from '../../app/context/AppScrollSurfaceContext';
import { ScrollToTopButton } from '../scroll/ScrollToTopButton';

it('appears past 600px of scrolling and takes the scroll surface back to the top', () => {
  const surface = document.createElement('main');
  surface.scrollTo = vi.fn() as typeof surface.scrollTo;
  render(
    <AppScrollSurfaceContext.Provider value={surface}>
      <ScrollToTopButton />
    </AppScrollSurfaceContext.Provider>
  );
  expect(screen.queryByRole('button', { name: 'Back to top' })).toBeNull();
  surface.scrollTop = 900;
  fireEvent.scroll(surface);
  fireEvent.click(screen.getByRole('button', { name: 'Back to top' }));
  expect(surface.scrollTo).toHaveBeenCalledWith(expect.objectContaining({ top: 0 }));
  surface.scrollTop = 100;
  fireEvent.scroll(surface);
  expect(screen.queryByRole('button', { name: 'Back to top' })).toBeNull();
});
