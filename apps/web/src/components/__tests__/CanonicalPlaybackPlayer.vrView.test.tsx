import React from 'react';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import CanonicalPlaybackPlayer from '../CanonicalPlaybackPlayer';
import { clearPlaybackSessions } from '../../platform/velvet/playbackSessions';
import { resolveCanonicalPlayback } from '../../platform/velvet/canonicalScenesSdk';

vi.mock('../../platform/velvet/canonicalScenesSdk', () => ({
  resolveCanonicalPlayback: vi.fn(),
  resolveCanonicalSceneAlias: vi.fn(),
  isCanonicalPlaybackReady: vi.fn().mockResolvedValue(true),
  revokeCanonicalPlayback: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../VidstackVideoPlayer', () => ({
  default: ({
    vrProjection,
    startInVRView,
    presentation,
  }: {
    vrProjection?: string;
    startInVRView?: boolean;
    presentation?: { viewMode?: string; stereoLayout: string; eyeOrder?: string };
  }) => (
    <div
      data-testid="player"
      data-projection={vrProjection ?? ''}
      data-start-in-vr={String(Boolean(startInVRView))}
      data-thumbnail-presentation={
        presentation
          ? `${presentation.viewMode}:${presentation.stereoLayout}:${presentation.eyeOrder}`
          : ''
      }
    />
  ),
}));
afterEach(() => {
  cleanup();
  clearPlaybackSessions();
  vi.clearAllMocks();
});

const playWith = async (
  presentation: { projection: string; stereoLayout: string; eyeOrder?: string },
  useVRViewer = false
) => {
  vi.mocked(resolveCanonicalPlayback).mockResolvedValue({
    sessionId: 'session',
    editionId: 'edition',
    presentation: { id: 'presentation', viewMode: 'viewport_2d', ...presentation },
    rendition: { id: 'rendition', durationMs: 8000 },
    masterManifestUrl: '/api/v1/playback-sessions/session/master.m3u8',
  } as unknown as Awaited<ReturnType<typeof resolveCanonicalPlayback>>);
  render(
    <CanonicalPlaybackPlayer
      sceneId="00000000-0000-4000-8000-000000000001"
      editionId="edition"
      presentationId="presentation"
      renditionId="rendition"
      title="Fixture"
      useVRViewer={useVRViewer}
    />
  );
  fireEvent.click(screen.getByRole('button', { name: 'Play Fixture' }));
  return screen.findByTestId('player');
};

it('starts side-by-side VR180 in the look-around view', async () => {
  const player = await playWith({
    projection: 'equirectangular_180',
    stereoLayout: 'side_by_side',
  });
  expect(player.dataset.projection).toBe('vr180-sbs-left');
  expect(player.dataset.startInVr).toBe('true');
});

it('starts mono 360 in the look-around view only when the scene uses the VR viewer', async () => {
  const flat = await playWith({ projection: 'equirectangular_360', stereoLayout: 'mono' });
  expect(flat.dataset.startInVr).toBe('false');
  cleanup();
  const viewer = await playWith({ projection: 'equirectangular_360', stereoLayout: 'mono' }, true);
  expect(viewer.dataset.startInVr).toBe('true');
});

it('hands the played presentation to the player, which crops its seek thumbnails to one eye', async () => {
  const player = await playWith({
    projection: 'equirectangular_180',
    stereoLayout: 'side_by_side',
    eyeOrder: 'unspecified',
  });
  expect(player.dataset.thumbnailPresentation).toBe('viewport_2d:side_by_side:unspecified');
});
