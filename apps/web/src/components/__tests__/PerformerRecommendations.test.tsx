import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import PerformerRecommendations from '../PerformerRecommendations';
import {
  listEntityRecommendations,
  type RecommendationItem,
  type RecommendationPage,
} from '../../platform/velvet/recommendationsSdk';
import type { FeedReason } from '../../utils/recommendations';
import type { ExcludedEntities } from '../../platform/settings/entityExclusions';
import type { RecommendationFeedback } from '../../modules/user-data/recommendationFeedback';

const state = vi.hoisted(() => ({
  excludedEntities: { scenes: [], studios: [], performers: [], tags: [] } as ExcludedEntities,
  feedback: [] as RecommendationFeedback[],
  contentCategory: 'all' as 'all' | 'straight' | 'gay' | 'trans',
}));

vi.mock('../../platform/velvet/recommendationsSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../platform/velvet/recommendationsSdk')>()),
  listEntityRecommendations: vi.fn(),
}));
vi.mock('../../app/context/SettingsProvider', () => ({
  useSettings: () => ({
    excludedEntities: state.excludedEntities,
    contentCategory: state.contentCategory,
  }),
}));
vi.mock('../../modules/recommendations/useRecommendationFeedback', () => ({
  useRecommendationFeedback: () => ({
    items: state.feedback,
    update: vi.fn(),
    undo: null,
    error: false,
    enabled: true,
    canChoose: false,
  }),
}));
vi.mock('../../modules/recommendations/RecommendationFeedbackStatus', () => ({
  default: () => null,
}));
vi.mock('../../modules/playback/continuationStore', () => ({
  saveCanonicalContinuation: vi.fn(),
}));
vi.mock('../CanonicalSceneCard', () => ({
  default: ({ scene, feedReason }: { scene: { title: string }; feedReason: FeedReason }) => (
    <article>
      <h3>{scene.title}</h3>
      <p>
        {feedReason.type === 'similar'
          ? `${feedReason.context ?? 'performer'}: ${[
              ...feedReason.performers,
              ...feedReason.studios,
              ...feedReason.tags,
            ].join(', ')}`
          : feedReason.type}
      </p>
    </article>
  ),
}));

const costar = { id: 'co-star', name: 'Shared star' };
const studio = { id: 'studio-1', name: 'Shared studio' };
const item = (
  id: string,
  title: string,
  entities: { performers?: (typeof costar)[]; studios?: (typeof studio)[] }
): RecommendationItem =>
  ({
    scene: {
      id,
      libraryId: 'library-1',
      title,
      performers: entities.performers ?? [],
      studios: entities.studios ?? [],
      tags: [],
    },
    score: 0.5,
    reasons: [
      ...(entities.performers
        ? [{ code: 'shared_performers', entities: entities.performers }]
        : []),
      ...(entities.studios ? [{ code: 'shared_studios', entities: entities.studios }] : []),
    ],
    sources: ['related'],
  }) as unknown as RecommendationItem;
const page = (items: RecommendationItem[]): RecommendationPage =>
  ({
    items,
    nextCursor: null,
    revision: 'revision',
    algorithmVersion: 'catalog-v1',
    diagnostics: {},
  }) as unknown as RecommendationPage;

const renderRecommendations = (video?: 'vr' | 'flat') =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <PerformerRecommendations
        libraryId="library-1"
        performerId="performer-1"
        video={video}
        imagesAllowed
        isAdmin={false}
      />
    </QueryClientProvider>
  );
const titles = () =>
  within(screen.getByRole('list'))
    .getAllByRole('heading')
    .map((heading) => heading.textContent);

beforeEach(() => {
  vi.mocked(listEntityRecommendations).mockReset();
  state.excludedEntities = { scenes: [], studios: [], performers: [], tags: [] };
  state.feedback = [];
  state.contentCategory = 'all';
});

it('asks Core for the content category and shows the full page it returns', async () => {
  vi.mocked(listEntityRecommendations).mockResolvedValue(
    page([
      item('first', 'First scene', { performers: [costar] }),
      item('second', 'Second scene', { studios: [studio] }),
    ])
  );
  state.contentCategory = 'trans';
  renderRecommendations('flat');

  expect(await screen.findByRole('heading', { name: 'Second scene' })).toBeVisible();
  expect(titles()).toEqual(['First scene', 'Second scene']);
  expect(listEntityRecommendations).toHaveBeenCalledWith(
    'library-1',
    'performer-1',
    { limit: 24, video: 'flat', category: 'trans' },
    expect.anything()
  );
});

it("renders Core's ranked performer recommendations with performer-context reasons", async () => {
  vi.mocked(listEntityRecommendations).mockResolvedValue(
    page([
      item('best', 'Co-star discovery', { performers: [costar], studios: [studio] }),
      item('studio', 'Studio discovery', { studios: [studio] }),
    ])
  );
  renderRecommendations('vr');

  expect(await screen.findByRole('heading', { name: 'Co-star discovery' })).toBeVisible();
  expect(titles()).toEqual(['Co-star discovery', 'Studio discovery']);
  expect(screen.getByText('performer: Shared star, Shared studio')).toBeVisible();
  expect(listEntityRecommendations).toHaveBeenCalledWith(
    'library-1',
    'performer-1',
    { limit: 24, video: 'vr' },
    expect.anything()
  );
});

it('keeps account exclusions and recommendation feedback in the browser', async () => {
  vi.mocked(listEntityRecommendations).mockResolvedValue(
    page([
      item('excluded', 'Excluded co-star scene', { performers: [costar] }),
      item('dismissed', 'Dismissed scene', { studios: [studio] }),
      item('lowered', 'Lowered studio scene', { studios: [{ id: 'studio-2', name: 'Other' }] }),
      item('kept', 'Kept scene', { studios: [{ id: 'studio-3', name: 'Third' }] }),
    ])
  );
  state.excludedEntities = { ...state.excludedEntities, performers: [costar] };
  state.feedback = [
    { action: 'dismiss', kind: 'scene', id: 'dismissed', libraryId: 'library-1' },
    { action: 'less', kind: 'studio', id: 'studio-2', libraryId: 'library-1' },
  ] as RecommendationFeedback[];
  renderRecommendations();

  expect(await screen.findByRole('heading', { name: 'Kept scene' })).toBeVisible();
  expect(titles()).toEqual(['Kept scene', 'Lowered studio scene']);
  expect(listEntityRecommendations).toHaveBeenCalledWith(
    'library-1',
    'performer-1',
    { limit: 24 },
    expect.anything()
  );
});

it('shows the empty state for an empty page and retries a failed load', async () => {
  vi.mocked(listEntityRecommendations)
    .mockRejectedValueOnce(new Error('unavailable'))
    .mockResolvedValueOnce(page([]));
  renderRecommendations();

  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Recommendations could not be loaded.'
  );
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
  expect(await screen.findByText('No related recommendations are available yet.')).toBeVisible();
});
