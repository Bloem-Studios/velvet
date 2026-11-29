import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

vi.mock('../../../../platform/velvet/deviceCredentialsSdk', () => ({
  listAllDeviceCredentials: vi.fn(),
  adminRevokeDeviceCredential: vi.fn(),
}));

import MediaPlayersAdmin from '../MediaPlayersAdmin';
import {
  adminRevokeDeviceCredential,
  listAllDeviceCredentials,
  type AdminDeviceCredential,
} from '../../../../platform/velvet/deviceCredentialsSdk';

const paired: AdminDeviceCredential = {
  id: '7f1b2c3d-0000-4000-8000-000000000001',
  deviceName: 'Bedroom TV',
  purpose: 'general',
  createdAt: '2026-11-20T10:00:00Z',
  lastUsedAt: '2026-11-27T21:00:00Z',
  expiresAt: '2027-02-25T21:00:00Z',
  paired: true,
  clientName: 'Swiftfin',
  clientVersion: '1.3',
  accountId: 'a'.repeat(64),
};
const coded: AdminDeviceCredential = {
  id: '7f1b2c3d-0000-4000-8000-000000000002',
  deviceName: 'Office',
  purpose: 'general',
  createdAt: '2026-11-21T10:00:00Z',
  lastUsedAt: null,
  expiresAt: '2027-05-20T10:00:00Z',
  paired: false,
  clientName: '',
  clientVersion: '',
  accountId: 'b'.repeat(64),
};

const renderAdmin = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <MediaPlayersAdmin />
    </QueryClientProvider>
  );

afterEach(() => vi.clearAllMocks());

describe('MediaPlayersAdmin', () => {
  it("lists every account's players with their app, account and last use", async () => {
    vi.mocked(listAllDeviceCredentials).mockResolvedValue([paired, coded]);
    renderAdmin();
    const rows = await screen.findAllByRole('row');
    expect(rows).toHaveLength(3);
    expect(within(rows[1]).getByText('Bedroom TV')).toBeInTheDocument();
    expect(within(rows[1]).getByText('Swiftfin 1.3')).toBeInTheDocument();
    expect(within(rows[1]).getByText('a'.repeat(12))).toHaveAttribute('title', 'a'.repeat(64));
    expect(within(rows[2]).getByText('Username and code')).toBeInTheDocument();
    expect(within(rows[2]).getByText('Never used')).toBeInTheDocument();
  });

  it('removes a player after confirmation and reloads the list', async () => {
    vi.mocked(listAllDeviceCredentials).mockResolvedValueOnce([paired, coded]);
    vi.mocked(listAllDeviceCredentials).mockResolvedValue([coded]);
    vi.mocked(adminRevokeDeviceCredential).mockResolvedValue(undefined as never);
    renderAdmin();
    await userEvent.click(await screen.findByRole('button', { name: 'Remove Bedroom TV' }));
    await userEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(adminRevokeDeviceCredential).toHaveBeenCalledWith(paired.id);
    await waitFor(() => expect(screen.queryByText('Bedroom TV')).not.toBeInTheDocument());
  });

  it('labels a paired player that named neither its device nor its app', async () => {
    vi.mocked(listAllDeviceCredentials).mockResolvedValue([
      { ...paired, deviceName: '', clientName: '', clientVersion: '' },
    ]);
    renderAdmin();
    const rows = await screen.findAllByRole('row');
    expect(within(rows[1]).getByText('Media player')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove Media player' })).toBeInTheDocument();
  });

  it('says when no player is signed in and when the list fails', async () => {
    vi.mocked(listAllDeviceCredentials).mockResolvedValue([]);
    const { unmount } = renderAdmin();
    expect(await screen.findByText('No media players are signed in.')).toBeInTheDocument();
    unmount();
    vi.mocked(listAllDeviceCredentials).mockRejectedValue(new Error('down'));
    renderAdmin();
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t load media players');
  });
});
