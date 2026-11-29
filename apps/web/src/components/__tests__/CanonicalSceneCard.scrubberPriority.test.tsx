import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import CanonicalSceneCard from '../CanonicalSceneCard';
import { useSceneCardPreview } from '../SceneCardPreview';
import { resetScrubberPriorityForTests } from '../../modules/scrubber-priority/useScrubberPriority';
import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  Link: ({
    to,
    ...props
  }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
    to: string;
    params?: unknown;
    search?: unknown;
  }) => {
    delete props.params;
    delete props.search;
    return <a href={to} {...props} />;
  },
}));
vi.mock('../SceneCardPreview', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../SceneCardPreview')>()),
  useSceneCardPreview: vi.fn(() => ({
    interactions: {},
    preview: null,
    manualPreviewAllowed: true,
  })),
}));
vi.mock('../PolicyImage', () => ({ default: () => null }));
vi.mock('../../hooks/usePlaybackWarmIntent', () => ({ usePlaybackWarmIntent: () => ({}) }));
vi.mock('../../platform/velvet/scrubberPrioritySdk', () => ({
  requestSceneScrubberPriority: vi.fn().mockResolvedValue({ prioritized: 1 }),
}));

const observed: Element[] = [];
class RecordingIntersectionObserver {
  observe(element: Element) {
    observed.push(element);
  }
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

const scene: CanonicalSceneListItem = {
  id: 'scene-1',
  libraryId: 'library-1',
  title: 'Waiting scene',
  description: '',
  performers: [],
  studios: [],
  tags: [],
  durationMs: 60000,
  width: 1920,
  height: 1080,
  isVr: false,
  interactive: false,
  organized: true,
  createdAt: '2026-09-08T00:00:00Z',
  updatedAt: '2026-09-08T00:00:00Z',
  artworkState: 'missing',
  artworkUrl: '',
  previewState: 'missing',
  previewUrl: '',
  scrubberState: 'pending',
  scrubberUrl: '',
};

let client: QueryClient;
const renderCard = (card: CanonicalSceneListItem) =>
  render(
    <QueryClientProvider client={client}>
      <CanonicalSceneCard scene={card} imagesAllowed />
    </QueryClientProvider>
  );

beforeEach(() => {
  observed.length = 0;
  vi.mocked(useSceneCardPreview).mockReturnValue({
    interactions: {},
    preview: null,
    manualPreviewAllowed: true,
  } as unknown as ReturnType<typeof useSceneCardPreview>);
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.stubGlobal('IntersectionObserver', RecordingIntersectionObserver);
});

afterEach(() => {
  cleanup();
  client.clear();
  resetScrubberPriorityForTests();
  vi.unstubAllGlobals();
});

describe('CanonicalSceneCard scrubber priority', () => {
  it('watches a card whose scrubber is still being generated', () => {
    const { container } = renderCard(scene);
    expect(observed).toEqual([container.querySelector('article')]);
  });

  it('watches a card whose hover preview is still being generated', () => {
    const { container } = renderCard({
      ...scene,
      scrubberState: 'ready',
      previewState: 'pending',
    });
    expect(observed).toEqual([container.querySelector('article')]);
  });

  it('watches a card whose only waiting asset is its VR hover preview', () => {
    const { container } = renderCard({
      ...scene,
      isVr: true,
      scrubberState: 'ready',
      previewState: 'ready',
      stereoPreviewState: 'pending',
    });
    expect(observed).toEqual([container.querySelector('article')]);
  });

  it('watches no card whose scrubber and preview are ready, failed, or never shown', () => {
    const settled = { ...scene, previewState: 'ready' as const };
    renderCard({ ...settled, id: 'ready', scrubberState: 'ready' });
    renderCard({ ...settled, id: 'failed', scrubberState: 'failed' });
    renderCard({ ...settled, id: 'preview-failed', scrubberState: 'ready', previewState: 'failed' });
    renderCard({
      ...settled,
      id: 'vr-settled',
      isVr: true,
      scrubberState: 'ready',
      stereoPreviewState: 'failed',
    });
    renderCard({ ...settled, id: 'older-server', scrubberState: 'ready', previewState: undefined });
    renderCard({ ...settled, id: 'no-duration', durationMs: 0 });
    vi.mocked(useSceneCardPreview).mockReturnValue({
      interactions: {},
      preview: null,
      manualPreviewAllowed: false,
    } as unknown as ReturnType<typeof useSceneCardPreview>);
    renderCard({ ...scene, id: 'images-off' });
    expect(observed).toEqual([]);
  });
});
