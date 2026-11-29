import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock('../../platform/velvet/deviceCredentialsSdk', () => ({
  approveQuickConnect: vi.fn(),
  createDevicePairingCode: vi.fn(),
  revokeAllDeviceCredentials: vi.fn(),
}));

import DevicePairingPanel from '../DevicePairingPanel';
import { queryKeys } from '../../platform/query/keys';
import {
  approveQuickConnect,
  createDevicePairingCode,
  revokeAllDeviceCredentials,
} from '../../platform/velvet/deviceCredentialsSdk';
import { VelvetSdkError } from '../../platform/velvet/sdkTransport';

const renderPanel = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries');
  render(
    <QueryClientProvider client={queryClient}>
      <DevicePairingPanel />
    </QueryClientProvider>
  );
  return { invalidate };
};

afterEach(() => vi.clearAllMocks());

describe('DevicePairingPanel', () => {
  it('shows a pairing code once, with when it stops working and the server address', async () => {
    vi.mocked(createDevicePairingCode).mockResolvedValue({
      code: 'abcd-efgh-jkmn',
      expiresAt: '2026-11-28T10:15:00Z',
    });
    renderPanel();
    expect(screen.getByText(`${window.location.origin}/jellyfin`)).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show a pairing code' }));

    const shown = await screen.findByRole('status');
    expect(shown).toHaveTextContent('abcd-efgh-jkmn');
    expect(shown).toHaveTextContent(/Works once, until .+\. You won’t see it again\./);
    await userEvent.click(screen.getByRole('button', { name: 'Done' }));
    expect(screen.queryByText('abcd-efgh-jkmn')).not.toBeInTheDocument();
    expect(createDevicePairingCode).toHaveBeenCalledTimes(1);
  });

  it('explains the limit on unused pairing codes', async () => {
    vi.mocked(createDevicePairingCode).mockRejectedValue(
      new VelvetSdkError('refused', 'device_pairing_limit')
    );
    renderPanel();
    await userEvent.click(screen.getByRole('button', { name: 'Show a pairing code' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'You already have several unused pairing codes.'
    );
  });

  it('approves a six-digit TV code typed with a space and names the device', async () => {
    vi.mocked(approveQuickConnect).mockResolvedValue({
      clientName: 'Swiftfin',
      deviceName: 'Bedroom TV',
    });
    const { invalidate } = renderPanel();
    const approve = screen.getByRole('button', { name: 'Approve' });
    const input = screen.getByRole('textbox', { name: 'Six-digit code' });
    await userEvent.type(input, '123');
    expect(approve).toBeDisabled();
    await userEvent.type(input, ' 456');
    await userEvent.click(approve);

    expect(approveQuickConnect).toHaveBeenCalledWith('123456');
    expect(await screen.findByText(/Approved Bedroom TV\./)).toBeInTheDocument();
    expect(input).toHaveValue('');
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.deviceTokens() });
  });

  it.each([
    ['quick_connect_code_not_found', 'No device is waiting with this code.'],
    ['quick_connect_rate_limited', 'Too many attempts just now.'],
    ['device_credentials_unavailable', 'Device sign-in is not set up on this server.'],
    ['internal_error', 'Couldn’t approve the code — try again'],
  ])('explains a refused approval (%s)', async (code, message) => {
    vi.mocked(approveQuickConnect).mockRejectedValue(new VelvetSdkError('refused', code));
    renderPanel();
    await userEvent.type(screen.getByRole('textbox', { name: 'Six-digit code' }), '654321');
    await userEvent.click(screen.getByRole('button', { name: 'Approve' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(message);
  });

  it('signs every player out only after confirmation', async () => {
    vi.mocked(revokeAllDeviceCredentials).mockResolvedValue(3);
    const { invalidate } = renderPanel();
    await userEvent.click(screen.getByRole('button', { name: 'Sign out everywhere' }));
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(revokeAllDeviceCredentials).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole('button', { name: 'Sign out everywhere' }));
    await userEvent.click(screen.getByRole('button', { name: 'Sign out all' }));
    await waitFor(() => expect(revokeAllDeviceCredentials).toHaveBeenCalledTimes(1));
    expect(await screen.findByText('Every media player was signed out.')).toBeInTheDocument();
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.deviceTokens() });
  });
});
