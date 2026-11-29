import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import PrivateRoute from '../PrivateRoute';

vi.mock('@tanstack/react-router', () => ({
  useLocation: () => ({ pathname: '/scenes', searchStr: '' }),
  useNavigate: () => vi.fn(),
}));
vi.mock('../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: null, isAuthenticated: false, isLoading: true }),
}));
vi.mock('../../config/runtime', () => ({
  configService: { getConfigSync: () => ({ VITE_DISABLE_AUTH: 'false' }) },
}));
vi.mock('../HomeRedirect', () => ({ default: () => null }));

describe('PrivateRoute session loading', () => {
  it('names the loading state and shows static text when motion is reduced', () => {
    render(
      <PrivateRoute>
        <p>Private</p>
      </PrivateRoute>
    );

    const status = screen.getByRole('status');
    expect(status).toHaveTextContent('Loading…');
    // The spinner is decorative; reduced motion freezes it, so the text becomes visible instead.
    expect(status.querySelector('.animate-spin')).toHaveAttribute('aria-hidden', 'true');
    expect(screen.getByText('Loading…')).toHaveClass('sr-only', 'motion-reduced:not-sr-only');
    expect(screen.queryByText('Private')).not.toBeInTheDocument();
  });
});
