import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import HapticSettings from './HapticSettings';

const hapticsMock = vi.hoisted(() => ({
  connectHandy: vi.fn(),
  connectLovense: vi.fn(),
  disconnectAll: vi.fn(),
  state: {
    handy: { connected: false, state: 'disconnected', deviceInfo: null },
    lovense: { connected: false, state: 'disconnected', toys: [] },
    funscriptLoaded: false,
    syncing: false,
  },
}));

vi.mock('../../../app/context/HapticProvider', () => ({
  useHaptics: () => ({
    state: hapticsMock.state,
    connectHandy: hapticsMock.connectHandy,
    connectLovense: hapticsMock.connectLovense,
    disconnectAll: hapticsMock.disconnectAll,
  }),
}));

describe('HapticSettings', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    hapticsMock.state = {
      handy: { connected: false, state: 'disconnected', deviceInfo: null },
      lovense: { connected: false, state: 'disconnected', toys: [] },
      funscriptLoaded: false,
      syncing: false,
    };
  });

  it('renders connected device controls as enabled', () => {
    render(<HapticSettings />);

    expect(screen.queryByText('Coming Soon')).toBeNull();
    expect(screen.getByLabelText('Handy connection key')).toBeEnabled();
    expect(screen.getByLabelText('Lovense local address')).toBeEnabled();
    expect(screen.getByLabelText('Lovense HTTPS port')).toBeEnabled();
  });

  it('connects Handy with the entered connection key', async () => {
    hapticsMock.connectHandy.mockResolvedValue(true);

    render(<HapticSettings />);

    fireEvent.change(screen.getByLabelText('Handy connection key'), {
      target: { value: 'handy-key' },
    });
    fireEvent.click(screen.getAllByRole('button', { name: 'Connect' })[0]);

    await waitFor(() => {
      expect(hapticsMock.connectHandy).toHaveBeenCalledWith('handy-key');
    });
    expect(await screen.findByText('Handy connected.')).toBeTruthy();
  });

  it('connects Lovense with the entered local API settings', async () => {
    hapticsMock.connectLovense.mockResolvedValue(true);

    render(<HapticSettings />);

    fireEvent.change(screen.getByLabelText('Lovense local address'), {
      target: { value: '192-168-1-50.lovense.club' },
    });
    fireEvent.change(screen.getByLabelText('Lovense HTTPS port'), {
      target: { value: '34568' },
    });
    fireEvent.click(screen.getAllByRole('button', { name: 'Connect' })[1]);

    await waitFor(() => {
      expect(hapticsMock.connectLovense).toHaveBeenCalledWith({
        domain: '192-168-1-50.lovense.club',
        httpsPort: '34568',
        platform: 'velvet',
      });
    });
    expect(await screen.findByText('Lovense connected.')).toBeTruthy();
  });

  it('allows disconnecting all connected haptic devices', () => {
    hapticsMock.state = {
      handy: {
        connected: true,
        state: 'connected',
        deviceInfo: { firmwareVersion: '1.0.0', hardwareModel: 'Handy', connected: true },
      },
      lovense: { connected: false, state: 'disconnected', toys: [] },
      funscriptLoaded: false,
      syncing: false,
    };

    render(<HapticSettings />);

    fireEvent.click(screen.getByRole('button', { name: 'Disconnect all' }));

    expect(hapticsMock.disconnectAll).toHaveBeenCalled();
  });
});
