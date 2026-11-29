import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import ArtworkLifecycleAdmin from '../ArtworkLifecycleAdmin';
import { queryKeys } from '../../../../platform/query/keys';

describe('ArtworkLifecycleAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('inspects, generates, selects, and resets deterministic cover artwork', async () => {
    const requests: Array<{ method: string; body: string }> = [];
    let status = 'missing';
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      const method = request.method;
      const body = method === 'GET' || method === 'HEAD' ? '' : await request.clone().text();
      requests.push({ method, body });
      const artwork = {
        libraryId: 'library-1',
        targetKind: 'scene',
        targetId: 'scene-1',
        role: 'cover',
        assetId: status === 'missing' ? '' : 'asset-1',
        recipeVersion: status === 'missing' ? '' : 'scene-cover-v1',
        status,
        url:
          status === 'ready' ? '/api/v1/libraries/library-1/generated-assets/asset-1/content' : '',
        createdAt: null,
        updatedAt: null,
      };
      if (method === 'POST') {
        if (request.url.endsWith('/regenerate')) {
          status = 'pending';
          return new Response(JSON.stringify({ asset: {}, job: {} }), {
            status: 202,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        status = 'pending';
        return new Response(
          JSON.stringify({ artwork: { ...artwork, status }, asset: {}, job: {} }),
          {
            status: 202,
            headers: { 'Content-Type': 'application/json' },
          }
        );
      }
      if (method === 'PUT') {
        status = 'ready';
        return new Response(JSON.stringify({ ...artwork, status, assetId: 'asset-existing' }), {
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (method === 'DELETE') {
        status = 'missing';
        return new Response(null, { status: 204 });
      }
      return new Response(JSON.stringify(artwork), {
        headers: { 'Content-Type': 'application/json' },
      });
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <ArtworkLifecycleAdmin libraryId="library-1" />
      </QueryClientProvider>
    );

    fireEvent.change(screen.getByLabelText('Target ID'), { target: { value: 'scene-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Inspect artwork' }));
    expect(await screen.findByText('Missing')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Generate cover' }));
    expect(await screen.findByText('Pending')).toBeTruthy();
    expect(requests.some((request) => request.method === 'POST')).toBe(true);

    fireEvent.change(screen.getByLabelText('Existing asset ID'), {
      target: { value: 'asset-existing' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Select existing asset' }));
    await waitFor(() => expect(requests.some((request) => request.method === 'PUT')).toBe(true));
    fireEvent.click(await screen.findByRole('button', { name: 'Regenerate cover' }));
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([input]) =>
          (input instanceof Request ? input.url : String(input)).endsWith('/regenerate')
        )
      ).toBe(true)
    );

    fireEvent.click(screen.getByRole('button', { name: 'Reset selection' }));
    await waitFor(() => expect(requests.some((request) => request.method === 'DELETE')).toBe(true));
    expect(requests.every((request) => !request.body.includes('/media/'))).toBe(true);
  });

  it('round-trips failed and stale artwork into regeneration without exposing server errors', async () => {
    let status: 'failed' | 'stale' | 'pending' = 'failed';
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      if (request.method === 'POST') {
        status = 'pending';
        return new Response(JSON.stringify({ asset: {}, job: {} }), {
          status: 202,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(
        JSON.stringify({
          libraryId: 'library-1',
          targetKind: 'scene',
          targetId: 'scene-1',
          role: 'cover',
          assetId: 'asset-1',
          recipeVersion: 'scene-cover-v1',
          status,
          url: '',
          createdAt: null,
          updatedAt: null,
        }),
        { headers: { 'Content-Type': 'application/json' } }
      );
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <ArtworkLifecycleAdmin libraryId="library-1" />
      </QueryClientProvider>
    );
    fireEvent.change(screen.getByLabelText('Target ID'), { target: { value: 'scene-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Inspect artwork' }));
    expect(await screen.findByText('Failed')).toBeTruthy();

    status = 'stale';
    await queryClient.invalidateQueries({ queryKey: queryKeys.catalogArtworkRoot() });
    expect(await screen.findByText('Stale')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Regenerate cover' }));
    expect(await screen.findByText('Pending')).toBeTruthy();

    vi.stubGlobal(
      'fetch',
      vi.fn(
        async () =>
          new Response(JSON.stringify({ message: '/data/generated/private.jpg failed' }), {
            status: 500,
            headers: { 'Content-Type': 'application/json' },
          })
      )
    );
    await queryClient.invalidateQueries({ queryKey: queryKeys.catalogArtworkRoot() });
    expect(
      await screen.findByText(
        'The artwork operation could not be completed. Try again or check the server logs.'
      )
    ).toBeTruthy();
    expect(screen.queryByText(/private\.jpg/)).toBeNull();
  });
});
