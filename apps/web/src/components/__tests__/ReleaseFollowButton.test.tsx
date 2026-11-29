import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { webcrypto } from 'node:crypto';
import { QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { queryClient } from '../../platform/query/client';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import ReleaseFollowButton from '../ReleaseFollowButton';
import { resetUserDataHome } from '../../modules/user-data/userDataHome';
import { observeOfflineAccount } from '../../modules/user-data/accountState';
import { accountSubject } from '../../platform/query/accountSubject';
const user = { id: 'alice', sub: 'alice', issuer: 'https://auth.test' };
vi.mock('../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: user }),
}));
afterEach(() => {
  cleanup();
  queryClient.clear();
  localStorage.clear();
  resetUserDataHome();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
it('requires a reviewed source performer identity before creating a release follow', async () => {
  observeOfflineAccount(accountSubject(user));
  vi.stubGlobal('crypto', webcrypto);
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user')
      return Response.json({
        authenticated: true,
        user: user,
      });
    if (url.pathname === '/api/v1/system/info')
      return Response.json({ userData: { available: false, enabled: true } });
    if (url.pathname.startsWith('/api/v1/release-sources/'))
      return Response.json({
        outcome: 'failed',
        items: [],
        failure: { code: 'permission_denied', retryAfterSeconds: 21600 },
      });
    throw new Error('Unexpected request ' + url.pathname);
  });
  render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <TanStackRouterTestProvider>
          <ReleaseFollowButton libraryId="main" performerId="performer-a" name="Alice" />
        </TanStackRouterTestProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  const button = await screen.findByRole('button', { name: 'Follow releases' });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
  fireEvent.change(screen.getByLabelText('JavDB performer URL or actor ID'), {
    target: { value: 'https://evil.example/actors/ActorA' },
  });
  expect(screen.getByRole('button', { name: 'Start following' })).toBeDisabled();
  fireEvent.change(screen.getByLabelText('JavDB performer URL or actor ID'), {
    target: { value: 'https://javdb.com/actors/ActorA' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Start following' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(await screen.findByRole('button', { name: 'Following releases' })).toHaveAttribute(
    'aria-pressed',
    'true'
  );
});
