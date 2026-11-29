import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';

import type { CanonicalScene } from '../../platform/velvet/canonicalScenesSdk';
import SceneAdvancedGeneration from '../SceneAdvancedGeneration';

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const scene = {
  id: 'scene-1',
  library: { id: 'main', name: 'Main' },
  editions: [{ presentations: [{ renditions: [] }] }],
} as unknown as CanonicalScene;

const rendition = {
  id: 'rendition-1',
  durationMs: 60_000,
  blob: { id: 'blob-1' },
} as CanonicalScene['editions'][number]['presentations'][number]['renditions'][number];

it('queues custom preview, marker outputs and a compatibility transcode with explicit parameters', async () => {
  const writes: Array<{ path: string; body: Record<string, unknown> }> = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    const path = new URL(request.url).pathname;
    if (request.method === 'GET' && path.endsWith('/scenes/scene-1/markers')) {
      return Response.json({
        items: [
          {
            id: 'marker-1',
            sceneId: 'scene-1',
            title: 'Opening',
            startMs: 5000,
            endMs: 9000,
            tags: [],
            editionTimings: [],
          },
        ],
        targets: [],
        total: 1,
        nextCursor: null,
      });
    }
    if (request.method === 'POST') {
      writes.push({ path, body: await request.json() });
      return Response.json({
        asset: { id: `asset-${writes.length}`, status: 'pending' },
        artwork: { assetId: `asset-${writes.length}`, status: 'pending' },
        job: { id: `job-${writes.length}` },
      });
    }
    return new Response(null, { status: 404 });
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <SceneAdvancedGeneration scene={scene} rendition={rendition} />
    </QueryClientProvider>
  );

  fireEvent.click(screen.getByText('Advanced generation'));
  fireEvent.change(screen.getByLabelText('Start (seconds)'), { target: { value: '12' } });
  fireEvent.change(screen.getByLabelText('Duration (seconds)'), { target: { value: '7' } });
  fireEvent.click(screen.getByRole('button', { name: 'Generate custom preview' }));
  await waitFor(() => expect(writes).toHaveLength(1));

  await screen.findByRole('option', { name: 'Opening' });
  fireEvent.change(screen.getByLabelText('Marker'), { target: { value: 'marker-1' } });
  fireEvent.click(screen.getByRole('button', { name: 'Generate marker screenshot' }));
  fireEvent.click(screen.getByRole('button', { name: 'Generate marker clip' }));
  fireEvent.change(screen.getByLabelText('Maximum resolution'), { target: { value: '720' } });
  fireEvent.click(screen.getByRole('button', { name: 'Queue compatibility transcode' }));
  await waitFor(() => expect(writes).toHaveLength(4));

  expect(writes[0]).toMatchObject({
    path: '/api/v1/libraries/main/generated-assets/seek',
    body: { type: 'preview', startMs: 12000, durationMs: 7000, width: 640, height: 360 },
  });
  expect(writes[1].path).toBe('/api/v1/libraries/main/artwork/marker/marker-1/marker');
  expect(writes[2]).toMatchObject({
    path: '/api/v1/libraries/main/generated-assets/clips',
    body: { startMs: 5000, durationMs: 4000 },
  });
  expect(writes[3]).toMatchObject({
    path: '/api/v1/libraries/main/renditions/rendition-1/transcodes',
    body: {
      capabilities: {
        containers: ['mp4'],
        videoCodecs: ['h264'],
        audioCodecs: ['aac'],
        maxHeight: 720,
        allowRemux: false,
        allowTranscode: true,
      },
    },
  });
});
