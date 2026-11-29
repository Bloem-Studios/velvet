import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import HelpLauncher from '../HelpLauncher';
import { startHelpTour } from '../helpTour';

const getConfigSync = vi.hoisted(() => vi.fn());

vi.mock('../../../config/runtime', () => ({
  configService: {
    getConfigSync,
  },
}));

vi.mock('../helpTour', () => ({
  startHelpTour: vi.fn(async () => true),
}));

describe('HelpLauncher', () => {
  beforeEach(() => {
    getConfigSync.mockReturnValue({ VITE_ENABLE_HELP: false });
    vi.mocked(startHelpTour).mockClear();
  });

  it('does not render a help action when help is disabled', () => {
    render(<HelpLauncher />);

    expect(screen.queryByRole('button', { name: 'Start help tour' })).not.toBeInTheDocument();
  });

  it('starts the help tour when help is enabled and clicked', async () => {
    getConfigSync.mockReturnValue({ VITE_ENABLE_HELP: true });

    render(<HelpLauncher />);

    fireEvent.click(screen.getByRole('button', { name: 'Start help tour' }));

    await waitFor(() => {
      expect(startHelpTour).toHaveBeenCalledWith({ enabled: true });
    });
  });
});
