import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import Login from '../Login';

const loginMock = vi.hoisted(() => vi.fn());

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    isAuthenticated: false,
    login: loginMock,
    isLoading: false,
  }),
}));

vi.mock('../../../config/runtime', () => ({
  configService: {
    getConfigSync: () => ({
      VITE_APP_NAME: 'STASH',
      VITE_DISABLE_AUTH: 'false',
    }),
  },
}));

describe('Login copy', () => {
  beforeEach(() => {
    loginMock.mockClear();
    window.sessionStorage.clear();
  });

  it('does not send authentication routes back through the login redirect', async () => {
    render(
      <TanStackRouterTestProvider
        initialEntries={[
          '/login?returnTo=%2Fauth%2Flogin%3FreturnTo%3D%252Flogin%253FreturnTo%253D%25252Fadmin',
        ]}
      >
        <Login />
      </TanStackRouterTestProvider>
    );

    await screen.findByText('Signing you in');
    expect(loginMock).toHaveBeenCalledWith('/');
  });

  it('uses calm sign-in guidance while redirecting', async () => {
    render(
      <TanStackRouterTestProvider initialEntries={['/login']}>
        <Login />
      </TanStackRouterTestProvider>
    );

    expect(await screen.findByText('Signing you in')).toBeTruthy();
    expect(screen.getByText('If nothing opens, refresh this page and try again.')).toBeTruthy();
  });

  it('contains a repeated redirect and requires an explicit retry', async () => {
    window.sessionStorage.setItem(
      'velvet.auth.login-attempt',
      JSON.stringify({ returnTo: '/', attemptedAt: Date.now() })
    );

    render(
      <TanStackRouterTestProvider initialEntries={['/login']}>
        <Login />
      </TanStackRouterTestProvider>
    );

    expect(await screen.findByText('Sign-in did not open')).toBeTruthy();
    expect(loginMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Retry sign-in' }));
    expect(loginMock).toHaveBeenCalledTimes(1);
    expect(loginMock).toHaveBeenCalledWith('/');
  });
});
