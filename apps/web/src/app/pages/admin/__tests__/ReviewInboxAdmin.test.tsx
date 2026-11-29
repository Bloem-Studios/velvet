import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import ReviewInboxAdmin from '../ReviewInboxAdmin';

afterEach(() => vi.unstubAllGlobals());

it('requests server-filtered results and clears selection when the review filter changes', async () => {
  const requests: string[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request | string) => {
      const url = typeof input === 'string' ? input : input.url;
      requests.push(url);
      if (url.endsWith('/match-evidence')) return Response.json({ studioHints: [] });
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'scene-1',
              libraryId: 'library-1',
              title: 'Test scene',
              studios: [],
              artworkState: 'missing',
            },
          ],
          total: 1,
          nextCursor: null,
        }),
        { headers: { 'Content-Type': 'application/json' } }
      );
    })
  );
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ReviewInboxAdmin libraryId="library-1" />
    </QueryClientProvider>
  );
  const selection = await screen.findByRole('checkbox', { name: 'Select Test scene' });
  fireEvent.click(selection);
  expect(screen.getByRole('button', { name: 'Refresh selected metadata (1)' })).toBeEnabled();
  fireEvent.change(screen.getByLabelText('Review filter'), {
    target: { value: 'missing_artwork' },
  });
  await waitFor(() =>
    expect(requests.some((url) => url.includes('review=missing_artwork'))).toBe(true)
  );
  expect(screen.getByRole('button', { name: 'Refresh selected metadata (0)' })).toBeDisabled();
  fireEvent.change(screen.getByLabelText('Review filter'), { target: { value: 'linking' } });
  await waitFor(() => expect(requests.some((url) => url.includes('review=linking'))).toBe(true));
  expect(screen.getByRole('option', { name: 'Studio and performer reviews' })).toBeInTheDocument();
  expect(
    screen.getByText(
      /Studio and performer reviews list scenes where a provider names a different studio/
    )
  ).toBeVisible();
});

it('shows folder studio provenance before opening review and preserves attached studios', async () => {
  const requests: Request[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request | string) => {
      const request = typeof input === 'string' ? new Request(input) : input;
      requests.push(request);
      const path = new URL(request.url).pathname;
      if (path.endsWith('/scenes')) {
        return Response.json({
          items: [
            { id: 'folder', title: 'Another Patient Day', studios: [] },
            {
              id: 'attached',
              title: 'Attached scene',
              studios: [{ id: 'studio', name: 'Eden Angle' }],
            },
            { id: 'unknown', title: 'Unknown scene', studios: [] },
            { id: 'failed', title: 'Unavailable scene', studios: [] },
          ].map((item) => ({ ...item, libraryId: 'library-1', artworkState: 'ready' })),
          total: 4,
          nextCursor: null,
        });
      }
      if (path.includes('/failed/')) return new Response(null, { status: 503 });
      return Response.json({ studioHints: path.includes('/folder/') ? ['FTVGirls'] : [] });
    })
  );
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ReviewInboxAdmin libraryId="library-1" />
    </QueryClientProvider>
  );

  expect(await screen.findByText('FTVGirls (from folder) · Cover: ready')).toBeVisible();
  expect(screen.getByText('Eden Angle · Cover: ready')).toBeVisible();
  expect(await screen.findByText('No studio identified · Cover: ready')).toBeVisible();
  expect(await screen.findByText('Studio unavailable · Cover: ready')).toBeVisible();
  expect(screen.queryByText('No studio attached')).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'Close review' })).not.toBeInTheDocument();
  expect(requests.every((request) => request.method === 'GET')).toBe(true);
  expect(requests.some((request) => request.url.includes('/attached/'))).toBe(false);
});
