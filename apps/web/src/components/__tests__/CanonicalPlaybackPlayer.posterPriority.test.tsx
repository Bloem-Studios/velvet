import React from 'react';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { queryClient } from '../../platform/query/client';
import CanonicalPlaybackPlayer from '../CanonicalPlaybackPlayer';
import { clearPlaybackSessions } from '../../platform/velvet/playbackSessions';

// The prominent player is the scene page's hero, so its poster is fetched at high priority.
// The stream never resolves here: the poster stays up behind the status.
vi.mock('../../platform/velvet/canonicalScenesSdk', () => ({
  resolveCanonicalPlayback: vi.fn(() => new Promise(() => undefined)),
  resolveCanonicalSceneAlias: vi.fn(),
  isCanonicalPlaybackReady: vi.fn().mockResolvedValue(true),
  revokeCanonicalPlayback: vi.fn().mockResolvedValue(undefined),
}));

afterEach(() => {
  cleanup();
  clearPlaybackSessions();
  queryClient.clear();
  vi.clearAllMocks();
});

const renderPlayer = (props: Partial<React.ComponentProps<typeof CanonicalPlaybackPlayer>>) =>
  render(
    <CanonicalPlaybackPlayer
      sceneId="00000000-0000-4000-8000-000000000001"
      editionId="edition"
      presentationId="presentation"
      renditionId="rendition"
      title="Fixture"
      prominent
      {...props}
    />
  );

it('fetches the prominent player poster at high priority while the stream is prepared', async () => {
  renderPlayer({ poster: '/art/scene.jpg' });

  expect(await screen.findByRole('status')).toHaveTextContent('Preparing…');
  expect(screen.getByRole('img', { name: 'Fixture cover' })).toHaveAttribute(
    'fetchpriority',
    'high'
  );
});

it('shows the caller poster content as given', async () => {
  renderPlayer({
    poster: '/art/scene.jpg',
    posterContent: <img src="/art/caller.jpg" alt="Caller cover" fetchPriority="high" />,
  });

  expect(await screen.findByRole('status')).toHaveTextContent('Preparing…');
  expect(screen.queryByRole('img', { name: 'Fixture cover' })).toBeNull();
  expect(screen.getByRole('img', { name: 'Caller cover' })).toHaveAttribute(
    'fetchpriority',
    'high'
  );
});
