import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import LocalMetadataImport from '../LocalMetadataImport';
afterEach(() => vi.restoreAllMocks());
it('requires a reviewed preview before importing and shows plugin availability errors', async () => {
  const writes: unknown[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    const body = await request.json();
    writes.push(body);
    if (writes.length === 1)
      return Response.json(
        { error: { code: 'local_metadata_unavailable', message: 'Plugin disabled' } },
        { status: 503 }
      );
    return Response.json({
      pluginVersion: '0.1.0',
      locationId: 'location',
      nfoFile: 'scene.nfo',
      digest: 'reviewed-digest',
      claims: [{ field: 'title', value: 'Local title' }],
      posterAvailable: true,
      applied: Boolean(body.apply),
      posterQueued: Boolean(body.apply),
    });
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { mutations: { retry: false } } })}
    >
      <LocalMetadataImport libraryId="main" sceneId="scene" />
    </QueryClientProvider>
  );
  expect(screen.queryByRole('button', { name: 'Import local metadata' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Preview local NFO' }));
  expect(
    await screen.findByText('Install and enable Local NFO Metadata in Plugins, then try again.')
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Preview local NFO' }));
  expect(await screen.findByText('Local title')).toBeInTheDocument();
  expect(screen.getByText('Local poster available.')).toBeInTheDocument();
  expect(writes).toEqual([{}, {}]);
  fireEvent.click(screen.getByRole('button', { name: 'Import local metadata' }));
  await waitFor(() =>
    expect(writes[2]).toEqual({
      apply: true,
      locationId: 'location',
      expectedDigest: 'reviewed-digest',
    })
  );
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Local metadata imported. Manual edits are preserved.'
  );
});
