import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import ArtworkFramingEditor from '../ArtworkFramingEditor';

afterEach(() => vi.restoreAllMocks());

it('crops the original with the chosen framing and restores the uncropped image', async () => {
  const writes: Array<{ method: string; body: any }> = [];
  let cropped = false;
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    if (request.method !== 'GET') {
      writes.push({ method: request.method, body: await request.json() });
      cropped = request.method === 'POST';
    }
    const artwork = {
      assetId: cropped ? 'crop' : 'original',
      status: 'ready',
      url: '/image.jpg',
      ...(cropped
        ? {
            framing: { sourceAssetId: 'original', x: 0.25, y: 0, width: 0.5, height: 1 },
            framingSourceUrl: '/original.jpg',
          }
        : {}),
    };
    return Response.json(request.method === 'POST' ? { artwork, asset: { id: 'crop' } } : artwork);
  });
  const draw = vi.fn();
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage: draw } as any);
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) =>
    callback(new Blob(['pixels'], { type: 'image/jpeg' }))
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ArtworkFramingEditor
        target={{ libraryId: 'main', targetKind: 'scene', targetId: 'scene', role: 'cover' }}
        imagesAllowed={true}
        onChanged={() => undefined}
      />
    </QueryClientProvider>
  );
  fireEvent.click(await screen.findByRole('button', { name: 'Frame artwork' }));
  const image = screen.getByAltText('Artwork framing preview');
  Object.defineProperties(image, { naturalWidth: { value: 2000 }, naturalHeight: { value: 1000 } });
  fireEvent.load(image);
  fireEvent.change(screen.getByLabelText('Aspect ratio'), { target: { value: '1' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply framing' }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].method).toBe('POST');
  expect(writes[0].body.framing).toEqual({
    sourceAssetId: 'original',
    x: 0.25,
    y: 0,
    width: 0.5,
    height: 1,
  });
  expect(draw).toHaveBeenCalledWith(image, 500, 0, 1000, 1000, 0, 0, 1000, 1000);
  fireEvent.click(await screen.findByRole('button', { name: 'Full image' }));
  await waitFor(() => expect(writes[1]).toEqual({ method: 'PUT', body: { assetId: 'original' } }));
  await waitFor(() =>
    expect(screen.queryByRole('button', { name: 'Full image' })).not.toBeInTheDocument()
  );
});
