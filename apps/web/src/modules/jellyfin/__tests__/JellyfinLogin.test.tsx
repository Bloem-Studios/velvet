import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const navigate = vi.hoisted(() => vi.fn());
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
}));

import JellyfinLogin from '../pages/JellyfinLogin';
import { clearJellyfinSession, getJellyfinAccessToken } from '../jellyfinSession';

describe('JellyfinLogin', () => {
  beforeEach(() => {
    localStorage.setItem('jellyfin_access_token', 'legacy:persisted');
    global.fetch = vi.fn(async () =>
      Response.json({ AccessToken: 'viewer:abcd-efgh-jkmn', User: { Id: 'user-1' } })
    ) as typeof fetch;
  });

  afterEach(() => {
    navigate.mockReset();
    clearJellyfinSession();
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it('keeps the device access token in sessionStorage only and purges the legacy copy', async () => {
    render(<JellyfinLogin />);

    fireEvent.change(screen.getByPlaceholderText('Paste token here'), {
      target: { value: 'viewer:abcd-efgh-jkmn' },
    });
    fireEvent.submit(screen.getByPlaceholderText('Paste token here').closest('form')!);

    await waitFor(() => expect(getJellyfinAccessToken()).toBe('viewer:abcd-efgh-jkmn'));
    expect(sessionStorage.getItem('jellyfin_mode')).toBe('true');
    expect(localStorage.getItem('jellyfin_access_token')).toBeNull();
    expect(JSON.stringify({ ...localStorage })).not.toContain('abcd-efgh-jkmn');

    const [, init] = vi.mocked(global.fetch).mock.calls[0];
    expect(JSON.parse(String(init?.body))).toEqual({
      Username: 'User',
      Pw: 'viewer:abcd-efgh-jkmn',
    });
  });

  // The TV browser surface is gone. Browsing opens the standard Scenes page rather
  // than Home, which a Jellyfin WebView would send straight back to this login page.
  it('opens the standard Scenes page from Browse Media after signing in', async () => {
    render(<JellyfinLogin />);

    fireEvent.change(screen.getByPlaceholderText('Paste token here'), {
      target: { value: 'viewer:abcd-efgh-jkmn' },
    });
    fireEvent.submit(screen.getByPlaceholderText('Paste token here').closest('form')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Browse Media' }));

    expect(navigate).toHaveBeenCalledWith({ to: '/scenes' });
  });

  it('announces a rejected token through a live region', async () => {
    global.fetch = vi.fn(async () =>
      Response.json({ message: 'Invalid token' }, { status: 401 })
    ) as typeof fetch;
    render(<JellyfinLogin />);

    fireEvent.change(screen.getByPlaceholderText('Paste token here'), {
      target: { value: 'viewer:wrong' },
    });
    fireEvent.submit(screen.getByPlaceholderText('Paste token here').closest('form')!);

    expect((await screen.findByRole('alert')).textContent).toMatch(/Invalid token/);
  });
});
