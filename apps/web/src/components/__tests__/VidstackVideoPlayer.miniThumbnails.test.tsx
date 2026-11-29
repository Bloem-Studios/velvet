import React from 'react';
import { render, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import VidstackVideoPlayer from '../VidstackVideoPlayer';

const layout = vi.hoisted(() => ({ thumbnails: undefined as unknown }));

vi.mock('@vidstack/react', () => ({
  MediaPlayer: ({ children }: React.PropsWithChildren<Record<string, unknown>>) => (
    <div data-media-player="">{children}</div>
  ),
  SeekButton: ({ seconds, ...props }: React.PropsWithChildren<{ seconds: number }>) => (
    <button data-seconds={seconds} {...props} />
  ),
  Poster: () => null,
  MediaProvider: ({ children }: React.PropsWithChildren) => (
    <div>
      {children}
      <video />
    </div>
  ),
  Track: () => null,
  isHLSProvider: () => false,
}));
vi.mock('@vidstack/react/player/layouts/default', () => ({
  DefaultVideoLayout: ({ thumbnails }: { thumbnails?: string }) => {
    layout.thumbnails = thumbnails;
    return null;
  },
  DefaultMenuItem: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  defaultLayoutIcons: {},
}));
vi.mock('../VR180ProjectionSurface', () => ({ default: () => null }));
// The mini player resolves its own plan by scene; this is that plan.
vi.mock('../../hooks/useCanonicalPlaybackSource', () => ({
  useCanonicalPlaybackSource: ({ sceneId }: { sceneId?: string }) => ({
    plan: sceneId
      ? {
          masterManifestUrl: '/api/v1/playback-sessions/session/master.m3u8',
          presentation: {
            viewMode: 'viewport_2d',
            stereoLayout: 'top_bottom',
            eyeOrder: 'left_first',
          },
        }
      : undefined,
    source: sceneId ? '/api/v1/playback-sessions/session/master.m3u8' : null,
    failed: false,
    retry: vi.fn(),
    restartAt: vi.fn(),
    handleSourceFailure: vi.fn(),
    startPosition: 0,
    streamStart: 0,
    watchDirectPlay: false,
    offerColorFix: false,
    reportDirectPlayFailure: vi.fn(() => false),
  }),
}));

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  layout.thumbnails = undefined;
});

/** The mini player's seek thumbnail track for a top/bottom scene, as handed to Vidstack. */
const miniTrack = async () => {
  const blobs: Blob[] = [];
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: (blob: Blob) => {
      blobs.push(blob);
      return 'blob:mini';
    },
  });
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: () => undefined });
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue({
      ok: true,
      text: async () =>
        'WEBVTT\n\n00:00:00.000 --> 00:00:10.000\n../sprite/content#xywh=0,0,320,320\n',
    })
  );
  render(
    <VidstackVideoPlayer
      src=""
      sceneId="00000000-0000-4000-8000-000000000001"
      vttPath="/api/v1/libraries/library/generated-assets/vtt/content"
    />
  );
  await waitFor(() => expect(layout.thumbnails).toBe('blob:mini'));
  return new Promise<string>((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.readAsText(blobs[0]);
  });
};
const sprite = '/api/v1/libraries/library/generated-assets/sprite/content';

it('crops the mini player seek thumbnails to one eye from its own plan', async () => {
  expect(await miniTrack()).toContain(`${sprite}#xywh=0,0,320,160`);
});

it('keeps both eyes in the mini player seek thumbnails on a VR device', async () => {
  localStorage.setItem('vr_mode', 'true');
  expect(await miniTrack()).toContain(`${sprite}#xywh=0,0,320,320`);
});
