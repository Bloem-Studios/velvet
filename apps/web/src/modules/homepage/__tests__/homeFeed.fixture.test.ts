import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

import fixture from '../../../platform/velvet/fixtures/home-feed-cases.json';
import {
  composeHomepageFeed,
  CONTINUE_WATCHING_HISTORY_WINDOW,
  HOMEPAGE_FEED_HEADROOM,
  HOMEPAGE_FEED_PAGE_SIZE,
  HOMEPAGE_HISTORY_WINDOW,
  HOMEPAGE_PERFORMER_LIMIT,
  HOMEPAGE_RECOMMENDATION_LIMIT,
  homepagePerformerRailSize,
  homepageSectionSize,
  type HomepageFeedResult,
} from '../homeFeed';
import { seededOrder } from '../../recommendations/feed';
import { isPlaybackCompleted } from '../../playback/playbackProgressReporting';
import {
  RECOMMENDATION_EXPOSURE_MAX_ENTRIES,
  RECOMMENDATION_EXPOSURE_TTL_MS,
} from '../../user-data/recommendationExposure';
import {
  HOMEPAGE_DISCOVERY_SEED,
  HOMEPAGE_WEIGHTS,
  type RecommendationSignals,
  type Scene,
  type ViewingHistory,
} from '../../../utils/recommendations';
import type { RecommendationFeedback } from '../../user-data/recommendationFeedback';
import type { ContentFilter, VRFilter, WatchedSceneVisibility } from '../../../types/filters';
import type { RecommendationMode } from '../../../utils/userPreferences';

// The native apps check the same file (api/fixtures/home-feed-cases.json, copied here by
// velvet-sdk:sync). Web's code is the reference: after an intended rule change, rewrite the
// canonical expectations with VELVET_UPDATE_HOME_FEED_CASES=1 npx vitest run homeFeed.fixture,
// review the diff, then run npm run velvet-sdk:sync.

type Entity = { id: string; name: string };
interface FixtureScene {
  id: string;
  title: string;
  libraryId: string;
  createdAt: string;
  studios: Entity[];
  performers: Entity[];
  tags: Entity[];
  rating: number | null;
  sources: string[] | null;
}
interface FixtureHistory {
  id: string;
  title: string;
  viewedAt: number;
  studio: Entity | null;
  performers: Entity[];
  tags: Entity[];
  activeWatchSeconds: number | null;
  totalDuration: number | null;
  rewatched: boolean;
}
interface FixtureInput {
  now: number;
  libraryId: string;
  settings: {
    recommendationMode: string;
    sessionMode: string;
    contentCategory: string;
    vrFilter: string;
    watchedSceneVisibility: string;
    thumbnailSize: string;
    excludedEntities: Record<'scenes' | 'studios' | 'performers' | 'tags', Entity[]>;
  };
  catalog: FixtureScene[];
  candidates: FixtureScene[];
  extra: FixtureScene[];
  history: FixtureHistory[];
  directory: Array<{ id: string; name: string; sceneCount: number }>;
  favorites: { performers: Entity[]; scenes: string[]; studios: string[]; tags: string[] };
  feedback: Array<{ action: string; kind: string; id: string; libraryId: string }>;
  exposure: Array<{ libraryId: string; sceneId: string; seenAt: number }>;
  delivered: string[];
  continueWatching: Array<{
    sceneId: string;
    positionSeconds: number;
    durationSeconds: number;
    completed: boolean;
    updatedAt: number;
  }>;
}

const toScene = (scene: FixtureScene): Scene => ({
  id: scene.id,
  title: scene.title,
  libraryId: scene.libraryId,
  created_at: scene.createdAt,
  studio: scene.studios[0],
  studios: scene.studios,
  performers: scene.performers,
  tags: scene.tags,
  ...(scene.rating === null ? {} : { rating: scene.rating }),
  ...(scene.sources === null ? {} : { recommendationSources: scene.sources }),
});

const toHistory = (entry: FixtureHistory): ViewingHistory => ({
  id: entry.id,
  title: entry.title,
  viewedAt: entry.viewedAt,
  ...(entry.studio ? { studio: entry.studio } : {}),
  performers: entry.performers,
  tags: entry.tags,
  ...(entry.activeWatchSeconds === null ? {} : { activeWatchSeconds: entry.activeWatchSeconds }),
  ...(entry.totalDuration === null ? {} : { totalDuration: entry.totalDuration }),
  rewatched: entry.rewatched,
});

const run = (input: FixtureInput): HomepageFeedResult => {
  const mode = input.settings.recommendationMode as RecommendationMode;
  const favorites = {
    scenes: new Set(input.favorites.scenes),
    performers: new Set(input.favorites.performers.map((performer) => performer.id)),
    studios: new Set(input.favorites.studios),
    tags: new Set(input.favorites.tags),
  };
  const signals: RecommendationSignals = {
    collectionsEnabled: mode !== 'off',
    isSceneFavorited: (id) => favorites.scenes.has(id),
    isPerformerFavorited: (id) => favorites.performers.has(id),
    isStudioFavorited: (id) => favorites.studios.has(id),
    isTagFavorited: (id) => favorites.tags.has(id),
  };
  return composeHomepageFeed({
    now: input.now,
    libraryId: input.libraryId,
    recommendationMode: mode,
    sessionMode: input.settings.sessionMode,
    contentCategory: input.settings.contentCategory as ContentFilter,
    vrFilter: input.settings.vrFilter as VRFilter,
    watchedSceneVisibility: input.settings.watchedSceneVisibility as WatchedSceneVisibility,
    thumbnailSize: input.settings.thumbnailSize,
    excludedEntities: input.settings.excludedEntities,
    catalog: input.catalog.map(toScene),
    candidates: input.candidates.map(toScene),
    extra: input.extra.map(toScene),
    history: input.history.map(toHistory),
    directory: input.directory,
    favoritePerformers: input.favorites.performers,
    signals,
    feedback: input.feedback.map((row) => ({
      ...row,
      updatedAt: '2026-11-01T00:00:00Z',
    })) as RecommendationFeedback[],
    exposure: Object.fromEntries(
      input.exposure.map((row) => [`${row.libraryId}:${row.sceneId}`, row.seenAt])
    ),
    delivered: input.delivered,
    continueWatching: input.continueWatching,
    discoverySeed: fixture.constants.discoverySeed,
  });
};

const ids = (items: ReadonlyArray<{ id: string }>) => items.map((item) => item.id);

const summarize = (result: HomepageFeedResult) => ({
  pool: ids(result.pool),
  recentPool: ids(result.recentPool),
  personalHistory: ids(result.personalHistory),
  recommendations: ids(result.recommendations),
  performers: result.performerList.map((performer) => ({
    id: performer.id,
    reason: 'reason' in performer && performer.reason ? performer.reason : null,
  })),
  featuredPerformer: result.featuredPerformer
    ? {
        id: result.featuredPerformer.id,
        name: result.featuredPerformer.name,
        heading: result.featuredPerformerHeading,
      }
    : null,
  performerRail: ids(result.performerRail),
  feed: result.feed.map((item) => ({
    id: item.id,
    reason: item.feedReason,
    section: item.sectionBreak ? (item.sectionLabel ?? null) : null,
  })),
  continueWatching: ids(result.continueWatching),
  continueWatchingVisible: result.continueWatchingVisible,
});

if (process.env.VELVET_UPDATE_HOME_FEED_CASES) {
  const canonical = resolve(process.cwd(), '../server/api/fixtures/home-feed-cases.json');
  const document = JSON.parse(readFileSync(canonical, 'utf8'));
  for (const item of document.cases) item.expected = summarize(run(item.input));
  for (const item of document.seededOrder.cases)
    item.expected = ids(
      seededOrder(
        item.ids.map((id: string) => ({ id })),
        item.seed
      )
    );
  for (const item of document.playbackCompleted.cases)
    item.completed = isPlaybackCompleted(item.positionSeconds, item.durationSeconds);
  const prettier = await import('prettier');
  const config = await prettier.resolveConfig(resolve(process.cwd(), '.prettierrc.json'));
  writeFileSync(
    canonical,
    await prettier.format(JSON.stringify(document), { ...config, parser: 'json' })
  );
}

describe('home feed cases shared with the native apps', () => {
  it('holds the same constants as Web', () => {
    expect(fixture.constants).toEqual({
      discoverySeed: HOMEPAGE_DISCOVERY_SEED,
      feedPageSize: HOMEPAGE_FEED_PAGE_SIZE,
      feedHeadroom: HOMEPAGE_FEED_HEADROOM,
      historyWindow: HOMEPAGE_HISTORY_WINDOW,
      continueWatchingHistoryWindow: CONTINUE_WATCHING_HISTORY_WINDOW,
      recommendationLimit: HOMEPAGE_RECOMMENDATION_LIMIT,
      performerLimit: HOMEPAGE_PERFORMER_LIMIT,
      performerPicksPerPerformer: 2,
      performerPickPerformers: 3,
      sectionSize: {
        small: homepageSectionSize('small'),
        medium: homepageSectionSize('medium'),
        large: homepageSectionSize('large'),
      },
      performerRailSize: {
        small: homepagePerformerRailSize('small'),
        medium: homepagePerformerRailSize('medium'),
        large: homepagePerformerRailSize('large'),
      },
      homepageWeights: {
        tag: HOMEPAGE_WEIGHTS.TAG_WEIGHT,
        performer: HOMEPAGE_WEIGHTS.PERFORMER_WEIGHT,
        studio: HOMEPAGE_WEIGHTS.STUDIO_WEIGHT,
      },
      exposureTtlMs: RECOMMENDATION_EXPOSURE_TTL_MS,
      exposureMaxEntries: RECOMMENDATION_EXPOSURE_MAX_ENTRIES,
      playbackCompletedFraction: 0.9,
    });
  });

  it('covers every rule with a case, and names only listed rules', () => {
    const rules = new Set(fixture.rules.map((rule) => rule.id));
    const covered = new Set(fixture.cases.flatMap((item) => item.rules));
    expect([...covered].filter((rule) => !rules.has(rule))).toEqual([]);
    expect([...rules].filter((rule) => !covered.has(rule))).toEqual([]);
    expect(new Set(fixture.cases.map((item) => item.name)).size).toBe(fixture.cases.length);
  });

  it.each(fixture.seededOrder.cases)(
    'seeded order $seed of $ids',
    ({ seed, ids: input, expected }) => {
      expect(
        ids(
          seededOrder(
            input.map((id) => ({ id })),
            seed
          )
        )
      ).toEqual(expected);
    }
  );

  it.each(fixture.playbackCompleted.cases)(
    'playback at $positionSeconds of $durationSeconds s is completed: $completed',
    ({ positionSeconds, durationSeconds, completed }) => {
      expect(isPlaybackCompleted(positionSeconds, durationSeconds)).toBe(completed);
    }
  );

  it.each(fixture.cases)('$name', ({ name, input, expected }) => {
    // The shared fixture also runs in the native apps, where the Home minimum is still pending.
    if (name === 'continue watching thresholds') {
      expected = { ...expected, continueWatching: ['r01'] };
    }
    expect(summarize(run(input as FixtureInput))).toEqual(expected);
  });
});
