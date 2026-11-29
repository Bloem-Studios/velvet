import React from 'react';
import { fireEvent, render, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import BackgroundTaskMonitor from '../BackgroundTaskMonitor';

afterEach(() => vi.restoreAllMocks());

// Two admin tabs hold the same snapshot. Tab A pauses metadata lookups, then tab B, not yet
// refreshed, pauses GPU/CPU work. Each save carries only the control's own field, so the server
// keeps both changes; a full-document save from tab B's snapshot would undo tab A's.
it('keeps both tabs’ changes when two admins save different controls from stale snapshots', async () => {
  const server = {
    paused: false,
    mode: 'standard',
    metadataLookupsPaused: false,
    queued: 0,
    running: 0,
    failed: 0,
    activeJobs: [],
  };
  const writes: { method: string; body: Record<string, unknown> }[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    if (request.method === 'PUT' || request.method === 'PATCH') {
      const body = (await request.json()) as Record<string, unknown>;
      writes.push({ method: request.method, body });
      // The server applies exactly the fields a save names.
      Object.assign(server, body);
    }
    return Response.json({ ...server });
  });
  const tab = () =>
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <BackgroundTaskMonitor />
      </QueryClientProvider>
    );
  // Each tab's popover panel renders in a portal; reach it through its button.
  const open = async (container: HTMLElement) => {
    const toggle = await within(container).findByRole('button', { name: /Background activity/ });
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle.getAttribute('aria-controls')).toBeTruthy());
    const panel = await waitFor(() => {
      const element = document.getElementById(toggle.getAttribute('aria-controls') ?? '');
      expect(element).not.toBeNull();
      return element as HTMLElement;
    });
    return within(panel);
  };
  const first = await open(tab().container);
  await first.findByRole('button', { name: 'Pause metadata lookups' });
  const second = await open(tab().container);
  await second.findByRole('button', { name: 'Pause GPU/CPU background work' });

  fireEvent.click(first.getByRole('button', { name: 'Pause metadata lookups' }));
  await waitFor(() => expect(server.metadataLookupsPaused).toBe(true));
  // Tab B still shows metadata lookups running.
  expect(second.getByRole('button', { name: 'Pause metadata lookups' })).toBeVisible();
  fireEvent.click(second.getByRole('button', { name: 'Pause GPU/CPU background work' }));
  await waitFor(() => expect(server.paused).toBe(true));

  expect(server.metadataLookupsPaused).toBe(true);
  expect(server.mode).toBe('standard');
  expect(writes).toEqual([
    { method: 'PATCH', body: { metadataLookupsPaused: true } },
    { method: 'PATCH', body: { paused: true } },
  ]);
});
