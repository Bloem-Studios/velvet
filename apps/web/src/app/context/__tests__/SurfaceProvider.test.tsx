import React from 'react';
import { render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SurfaceProvider, useSurface } from '../SurfaceProvider';

const SurfaceModeProbe: React.FC = () => {
  const { surfaceMode } = useSurface();
  return <span data-testid="surface-mode">{surfaceMode}</span>;
};

const renderSurface = () =>
  render(
    <SurfaceProvider>
      <SurfaceModeProbe />
    </SurfaceProvider>
  );

describe('SurfaceProvider saved surface', () => {
  beforeEach(() => localStorage.clear());
  afterEach(() => vi.restoreAllMocks());

  // Velvet Web dropped its TV browser surface. A browser that saved it opens the
  // standard surface, and the saved value is rewritten so the old mode never comes back.
  it('opens a saved Big Screen surface as desktop and rewrites the saved value', () => {
    localStorage.setItem('surfaceMode', 'bigscreen');

    renderSurface();

    expect(screen.getByTestId('surface-mode')).toHaveTextContent('desktop');
    expect(localStorage.getItem('surfaceMode')).toBe('desktop');
  });

  it.each(['sfw', 'vr'])('keeps a saved %s surface', (mode) => {
    localStorage.setItem('surfaceMode', mode);

    renderSurface();

    expect(screen.getByTestId('surface-mode')).toHaveTextContent(mode);
    expect(localStorage.getItem('surfaceMode')).toBe(mode);
  });

  it('opens desktop without writing anything when nothing is saved', () => {
    renderSurface();

    expect(screen.getByTestId('surface-mode')).toHaveTextContent('desktop');
    expect(localStorage.getItem('surfaceMode')).toBeNull();
  });

  it('opens desktop when browser storage cannot be read', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('storage blocked');
    });

    renderSurface();

    expect(screen.getByTestId('surface-mode')).toHaveTextContent('desktop');
  });
});
