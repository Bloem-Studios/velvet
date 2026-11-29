import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import StorageLifecycleAdmin from '../StorageLifecycleAdmin';

describe('StorageLifecycleAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('requires confirmation and renders the durable operation result', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const request = input as Request;
      const path = new URL(request.url).pathname;
      if (path === '/api/v1/libraries') {
        return new Response(
          JSON.stringify({
            items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
            nextCursor: null,
          }),
          { headers: { 'Content-Type': 'application/json' } }
        );
      }
      if (path.endsWith('/files') && request.method === 'GET') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'location-1',
                libraryId: 'library-1',
                sourceId: 'source-1',
                blobId: 'blob-1',
                relativePath: 'movies/scene.mp4',
                size: 100,
                modifiedAt: 'now',
                observedAt: 'now',
                available: true,
                missingAt: null,
                inspection: {
                  status: 'completed',
                  attemptCount: 1,
                  durationMs: 1,
                  video: { width: 1, height: 1 },
                  audio: [],
                  hardwareAccelerationUsed: false,
                  startedAt: null,
                  inspectedAt: 'now',
                },
                createdAt: 'now',
                updatedAt: 'now',
              },
              {
                id: 'location-2',
                libraryId: 'library-1',
                sourceId: 'source-1',
                blobId: 'blob-2',
                relativePath: 'movies/other.mp4',
                size: 200,
                modifiedAt: 'now',
                observedAt: 'now',
                available: true,
                missingAt: null,
                inspection: {
                  status: 'completed',
                  attemptCount: 1,
                  durationMs: 1,
                  video: { width: 1, height: 1 },
                  audio: [],
                  hardwareAccelerationUsed: false,
                  startedAt: null,
                  inspectedAt: 'now',
                },
                createdAt: 'now',
                updatedAt: 'now',
              },
            ],
            targets: [],
            total: 1,
            nextCursor: null,
          }),
          { headers: { 'Content-Type': 'application/json' } }
        );
      }
      return new Response(
        JSON.stringify({
          id: 'operation-1',
          libraryId: 'library-1',
          sourceId: 'source-1',
          locationId: 'location-1',
          blobId: 'blob-1',
          action: 'trash',
          status: 'completed',
          createdAt: 'now',
          updatedAt: 'now',
        }),
        { headers: { 'Content-Type': 'application/json' } }
      );
    });
    vi.stubGlobal('fetch', fetchMock);
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <StorageLifecycleAdmin />
      </QueryClientProvider>
    );

    fireEvent.click(await screen.findByRole('radio', { name: /movies\/scene\.mp4/ }));
    fireEvent.change(screen.getByLabelText('Operation'), { target: { value: 'trash' } });
    expect(screen.getByRole('button', { name: 'Apply operation' })).toBeDisabled();
    fireEvent.click(screen.getByLabelText('I reviewed the selected file and operation.'));
    fireEvent.click(screen.getByRole('radio', { name: /movies\/other\.mp4/ }));
    expect(screen.getByRole('button', { name: 'Apply operation' })).toBeDisabled();
    fireEvent.click(screen.getByLabelText('I reviewed the selected file and operation.'));
    fireEvent.click(screen.getByRole('button', { name: 'Apply operation' }));
    expect(await screen.findByText(/operation-1/)).toBeTruthy();
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([request]) => request instanceof Request && request.method === 'POST'
        )
      ).toBe(true)
    );
  });
});
