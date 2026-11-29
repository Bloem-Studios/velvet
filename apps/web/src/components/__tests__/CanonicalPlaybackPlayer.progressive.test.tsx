import React, { useState } from 'react';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { queryClient } from '../../platform/query/client';
import { subtitleKey } from '../../platform/velvet/subtitlesApi';
import CanonicalPlaybackPlayer from '../CanonicalPlaybackPlayer';
import { clearPlaybackSessions } from '../../platform/velvet/playbackSessions';
import {
  isCanonicalPlaybackReady,
  resolveCanonicalPlayback,
  revokeCanonicalPlayback,
} from '../../platform/velvet/canonicalScenesSdk';

vi.mock('../../platform/velvet/canonicalScenesSdk', () => ({
  resolveCanonicalPlayback: vi.fn().mockResolvedValue({
    sessionId: 'session',
    editionId: 'edition',
    presentation: { id: 'presentation' },
    rendition: { id: 'rendition', durationMs: 8000 },
    masterManifestUrl: '/api/v1/playback-sessions/session/master.m3u8',
  }),
  resolveCanonicalSceneAlias: vi.fn(),
  isCanonicalPlaybackReady: vi.fn().mockResolvedValue(true),
  revokeCanonicalPlayback: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../VidstackVideoPlayer', () => ({
  default: ({
    textTracks = [],
    duration,
    src,
    onRetrySource,
    initialPosition,
    autoPlay,
    onCurrentTimeChange,
    onPlaybackStateChange,
  }: {
    textTracks?: {
      src: string;
      label?: string;
      language: string;
      kind: 'subtitles' | 'captions' | 'chapters';
    }[];
    duration: number;
    src: string;
    onRetrySource?: () => void;
    initialPosition?: number;
    autoPlay?: boolean;
    onCurrentTimeChange?: (position: number) => void;
    onPlaybackStateChange?: (isPlaying: boolean) => void;
  }) => (
    <>
      <video
        data-testid="player"
        data-duration={duration}
        data-position={initialPosition}
        data-autoplay={String(autoPlay)}
        src={src}
      >
        {textTracks.map((track) => (
          <track
            key={track.src}
            src={track.src}
            kind={track.kind}
            label={track.label}
            srcLang={track.language}
          />
        ))}
      </video>
      <button onClick={() => onPlaybackStateChange?.(true)}>Start playback</button>
      <button onClick={onRetrySource}>Retry stream</button>
      <button onClick={() => onCurrentTimeChange?.(2)}>Advance playback</button>
    </>
  ),
}));
beforeEach(() => {
  vi.mocked(isCanonicalPlaybackReady).mockReset().mockResolvedValue(true);
});
afterEach(() => {
  cleanup();
  clearPlaybackSessions();
  queryClient.clear();
  vi.clearAllMocks();
});

it('replaces the session when the player retries after initial playback', async () => {
  const Parent = () => {
    const [, setPlaybackPosition] = useState(0);
    return (
      <CanonicalPlaybackPlayer
        sceneId="00000000-0000-4000-8000-000000000001"
        editionId="edition"
        presentationId="presentation"
        renditionId="rendition"
        title="Fixture"
        prominent
        onCurrentTimeChange={setPlaybackPosition}
      />
    );
  };
  render(<Parent />);
  await screen.findByTestId('player');
  fireEvent.click(screen.getByRole('button', { name: 'Advance playback' }));
  expect(screen.getByTestId('player')).toHaveAttribute('data-position', '0');
  fireEvent.click(screen.getByRole('button', { name: 'Retry stream' }));
  // A viewer's retry never reuses the session it gave up on: it is revoked first.
  await waitFor(() => expect(resolveCanonicalPlayback).toHaveBeenCalledTimes(2));
  expect(revokeCanonicalPlayback).toHaveBeenCalledWith('session');
  expect(await screen.findByTestId('player')).toHaveAttribute('data-position', '2');
});
it('uses the full rendition duration while the EVENT playlist is still growing', async () => {
  render(
    <CanonicalPlaybackPlayer
      sceneId="00000000-0000-4000-8000-000000000001"
      editionId="edition"
      presentationId="presentation"
      renditionId="rendition"
      title="Fixture"
      prominent
    />
  );
  expect(await screen.findByTestId('player')).toHaveAttribute('data-duration', '8');
});
it('starts from a mini-player handoff position and forwards playback state', async () => {
  const onPlaybackStateChange = vi.fn();
  render(
    <CanonicalPlaybackPlayer
      sceneId="00000000-0000-4000-8000-000000000001"
      editionId="edition"
      presentationId="presentation"
      renditionId="rendition"
      title="Fixture"
      prominent
      initialPosition={95}
      autoPlay={false}
      onPlaybackStateChange={onPlaybackStateChange}
    />
  );
  const player = await screen.findByTestId('player');
  expect(player).toHaveAttribute('data-position', '95');
  expect(player).toHaveAttribute('data-autoplay', 'false');
  fireEvent.click(screen.getByRole('button', { name: 'Start playback' }));
  expect(onPlaybackStateChange).toHaveBeenCalledWith(true);
});

it('offers authorized scene subtitle attachments to the caption menu', async () => {
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    Response.json({
      items: [
        {
          label: 'English',
          language: 'en',
          url: '/api/v1/libraries/main/scenes/scene/subtitles/caption/content',
        },
      ],
    })
  );
  const { container } = render(
    <CanonicalPlaybackPlayer
      sceneId="scene"
      libraryId="main"
      editionId="edition"
      presentationId="presentation"
      renditionId="rendition"
      title="Captioned"
      prominent
    />
  );
  await waitFor(() =>
    expect(container.querySelector('track[srclang="en"]')).toHaveAttribute(
      'src',
      '/api/v1/libraries/main/scenes/scene/subtitles/caption/content'
    )
  );
  // Edits invalidate the shared cache while the current playback owner stays mounted.
  vi.mocked(globalThis.fetch).mockResolvedValue(Response.json({ items: [] }));
  await queryClient.invalidateQueries({ queryKey: subtitleKey('main', 'scene') });
  await waitFor(() => expect(container.querySelector('track')).not.toBeInTheDocument());
  vi.restoreAllMocks();
});

it('offers scene markers as a chapters track on the in-app player', async () => {
  vi.mocked(resolveCanonicalPlayback).mockResolvedValue({
    sessionId: 'session',
    editionId: 'edition',
    presentation: { id: 'presentation' },
    rendition: { id: 'rendition', durationMs: 8000 },
    masterManifestUrl: '/api/v1/playback-sessions/session/master.m3u8',
  } as Awaited<ReturnType<typeof resolveCanonicalPlayback>>);
  const priorCreate = Object.getOwnPropertyDescriptor(URL, 'createObjectURL');
  const priorRevoke = Object.getOwnPropertyDescriptor(URL, 'revokeObjectURL');
  const blobs: Blob[] = [];
  const revoke = vi.fn();
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: (blob: Blob) => {
      blobs.push(blob);
      return 'blob:chapters';
    },
  });
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: revoke });
  let unmount: (() => void) | undefined;
  try {
    const view = render(
      <CanonicalPlaybackPlayer
        sceneId="scene"
        editionId="edition"
        presentationId="presentation"
        renditionId="rendition"
        title="Chaptered"
        prominent
        chapters={[{ id: 'marker', title: 'Opening', startTime: 1, endTime: 3 }]}
      />
    );
    unmount = view.unmount;
    await waitFor(() =>
      expect(view.container.querySelector('track[kind="chapters"]')).toHaveAttribute(
        'src',
        'blob:chapters'
      )
    );
    expect(blobs[0].type).toBe('text/vtt');
  } finally {
    unmount?.();
    expect(revoke).toHaveBeenCalledWith('blob:chapters');
    if (priorCreate) Object.defineProperty(URL, 'createObjectURL', priorCreate);
    else delete (URL as { createObjectURL?: typeof URL.createObjectURL }).createObjectURL;
    if (priorRevoke) Object.defineProperty(URL, 'revokeObjectURL', priorRevoke);
    else delete (URL as { revokeObjectURL?: typeof URL.revokeObjectURL }).revokeObjectURL;
  }
});
