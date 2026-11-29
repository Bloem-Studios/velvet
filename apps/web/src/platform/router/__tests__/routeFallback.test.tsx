import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { RouteFallback } from '../appRouter';

describe('RouteFallback', () => {
  it('announces page loading to assistive technology', () => {
    render(<RouteFallback />);

    expect(screen.getByRole('status', { name: 'Loading page' })).toBeInTheDocument();
  });
});
