import React from 'react';
import { render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import Callback from '../Callback';

const navigate = vi.fn();
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
}));

describe('SPA sign-in callback fallback', () => {
  afterEach(() => {
    navigate.mockReset();
    vi.useRealTimers();
  });

  it('navigates home exactly once without a fixed delay and announces status', () => {
    vi.useFakeTimers();
    render(
      <React.StrictMode>
        <Callback />
      </React.StrictMode>
    );

    expect(screen.getByRole('status')).toHaveTextContent('Completing sign in...');
    expect(navigate).toHaveBeenCalledTimes(1);
    expect(navigate).toHaveBeenCalledWith({ to: '/', replace: true });

    vi.advanceTimersByTime(5000);
    expect(navigate).toHaveBeenCalledTimes(1);
  });

  it('uses pearl text tokens rather than pure white', () => {
    const { container } = render(<Callback />);
    expect(container.innerHTML).not.toMatch(/(text|border)-white\b/);
  });
});
