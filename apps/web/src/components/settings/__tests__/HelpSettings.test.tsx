import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import HelpSettings from '../HelpSettings';
import {
  OPEN_PROBLEM_REPORT_EVENT,
  resetProblemReportStatus,
} from '../../../modules/diagnostics/openProblemReport';
import { observeOfflineAccount } from '../../../modules/user-data/accountState';
import { resetProblemReportAccountWatch } from '../../../modules/diagnostics/problemReportAccount';

const signIn = (name: string) => {
  observeOfflineAccount(`oidc\0https://issuer.example\0${name}`, name[0].repeat(64));
  resetProblemReportAccountWatch();
};

beforeEach(() => signIn('alice'));

const sdk = vi.hoisted(() => ({
  readProblemReportStatus: vi.fn(),
  listOwnProblemReports: vi.fn(),
  deleteOwnProblemReport: vi.fn(),
}));
vi.mock('../../../platform/velvet/problemReportsSdk', () => sdk);

const renderHelp = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <HelpSettings />
    </QueryClientProvider>
  );

afterEach(() => {
  // Unmounted first, so resetting shared state never re-renders a finished test's screen.
  cleanup();
  vi.clearAllMocks();
  resetProblemReportStatus();
});

describe('Settings → Help', () => {
  it('is absent while the server does not accept reports from this sign-in', async () => {
    sdk.readProblemReportStatus.mockResolvedValue({ enabled: false, reason: 'not_permitted' });
    renderHelp();
    await waitFor(() => expect(sdk.readProblemReportStatus).toHaveBeenCalled());
    expect(screen.queryByText('Report a problem')).not.toBeInTheDocument();
  });

  it('opens the report sheet, lists sent reports and deletes one', async () => {
    const user = userEvent.setup();
    sdk.readProblemReportStatus.mockResolvedValue({ enabled: true, retentionDays: 14 });
    sdk.listOwnProblemReports.mockResolvedValue([
      {
        referenceCode: 'VLV-7K2M-9QXD',
        createdAt: '2026-11-20T10:00:00Z',
        expiresAt: '2026-12-04T10:00:00Z',
        parts: ['logs'],
        serverRedactions: 0,
      },
    ]);
    sdk.deleteOwnProblemReport.mockResolvedValue(undefined);
    const opened = vi.fn();
    window.addEventListener(OPEN_PROBLEM_REPORT_EVENT, opened);
    renderHelp();
    await user.click(await screen.findByRole('button', { name: 'Report a problem…' }));
    expect(opened).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole('button', { name: 'Sent reports' }));
    expect(await screen.findByText('VLV-7K2M-9QXD')).toBeInTheDocument();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    await user.click(screen.getByRole('button', { name: 'Delete report VLV-7K2M-9QXD' }));
    await waitFor(() =>
      expect(sdk.deleteOwnProblemReport).toHaveBeenCalledWith(
        expect.objectContaining({ subject: expect.stringContaining('alice') }),
        'VLV-7K2M-9QXD'
      )
    );
    window.removeEventListener(OPEN_PROBLEM_REPORT_EVENT, opened);
  });

  it("never shows one account's sent reports to the next", async () => {
    const user = userEvent.setup();
    sdk.readProblemReportStatus.mockResolvedValue({ enabled: true, retentionDays: 14 });
    sdk.listOwnProblemReports.mockImplementation(async (token: { subject: string }) =>
      token.subject.includes('alice')
        ? [
            {
              referenceCode: 'VLV-AAAA-0001',
              createdAt: '2026-11-20T10:00:00Z',
              expiresAt: '2026-12-04T10:00:00Z',
              parts: [],
              serverRedactions: 0,
            },
          ]
        : []
    );
    renderHelp();
    await user.click(await screen.findByRole('button', { name: 'Sent reports' }));
    expect(await screen.findByText('VLV-AAAA-0001')).toBeInTheDocument();
    act(() => signIn('bob'));
    await waitFor(() => expect(screen.queryByText('VLV-AAAA-0001')).not.toBeInTheDocument());
  });
});
