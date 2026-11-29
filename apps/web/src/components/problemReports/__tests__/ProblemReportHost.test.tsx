import { act, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import ProblemReportHost from '../ProblemReportHost';
import { openProblemReport } from '../../../modules/diagnostics/openProblemReport';
import {
  observeOfflineAccount,
  retireOfflineAccount,
} from '../../../modules/user-data/accountState';
import { resetProblemReportAccountWatch } from '../../../modules/diagnostics/problemReportAccount';

vi.mock('../ProblemReportDialog', () => ({
  default: ({ account }: { account: { subject: string } }) => (
    <div role="dialog" data-testid="sheet">
      {account.subject}
    </div>
  ),
}));

const signIn = (name: string) => {
  observeOfflineAccount(`oidc\0https://issuer.example\0${name}`, name[0].repeat(64));
  resetProblemReportAccountWatch();
};

beforeEach(() => signIn('alice'));
afterEach(() => vi.clearAllMocks());

describe('ProblemReportHost', () => {
  it('opens the sheet for the account signed in, and closes it with every report query when that account ends', async () => {
    const client = new QueryClient();
    client.setQueryData(
      ['velvet', 'problem-reports', 'own', 'list', 'alice', 1],
      ['VLV-AAAA-0001']
    );
    client.setQueryData(['admin', 'problem-reports', 'list', 'alice', 1, 'report', 'r'], {
      id: 'r',
    });
    client.setQueryData(['velvet', 'other'], 'kept');
    render(
      <QueryClientProvider client={client}>
        <ProblemReportHost queryClient={client} />
      </QueryClientProvider>
    );
    act(() => openProblemReport('settings'));
    expect((await screen.findByTestId('sheet')).textContent).toContain('alice');
    act(() => signIn('bob'));
    expect(screen.queryByTestId('sheet')).not.toBeInTheDocument();
    expect(client.getQueryCache().findAll({ queryKey: ['velvet', 'problem-reports'] })).toEqual([]);
    expect(client.getQueryCache().findAll({ queryKey: ['admin', 'problem-reports'] })).toEqual([]);
    expect(client.getQueryData(['velvet', 'other'])).toBe('kept');
  });

  it('does not open for nobody', () => {
    act(() => retireOfflineAccount());
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ProblemReportHost />
      </QueryClientProvider>
    );
    act(() => openProblemReport('settings'));
    expect(screen.queryByTestId('sheet')).not.toBeInTheDocument();
  });
});
