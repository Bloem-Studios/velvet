import { describe, expect, it } from 'vitest';

import {
  homepageFeaturedPerformer,
  homepageStrongestPerformer,
  homepageVisibleFeed,
} from '../homeFeed';
import { markFeedSections, seededOrder } from '../../recommendations/feed';
import {
  buildHomepageFeed,
  type FeedItem,
  type RecommendationSignals,
  type Scene,
  type ViewingHistory,
} from '../../../utils/recommendations';

const NOW = Date.parse('2026-11-12T00:00:00Z');
const noFavorites: RecommendationSignals = {
  collectionsEnabled: true,
  isSceneFavorited: () => false,
  isPerformerFavorited: () => false,
  isStudioFavorited: () => false,
  isTagFavorited: () => false,
};
const card = (id: string, feedReason: FeedItem['feedReason'], extra: Partial<FeedItem> = {}) =>
  ({ id, title: id, feedReason, ...extra }) as FeedItem;

describe('home feed rules', () => {
  it('assigns headings on the final order and drops headings that moved with their card', () => {
    const feed = [
      card('a', { type: 'new_release' }, { sectionBreak: true, sectionLabel: 'Just Added' }),
      card('b', { type: 'discovery' }),
      card('c', { type: 'discovery' }),
    ];
    const visible = homepageVisibleFeed(feed, new Set(['a']), 'medium');
    expect(visible.map((item) => [item.id, item.sectionLabel ?? null])).toEqual([
      ['b', 'You Might Like'],
      ['c', null],
    ]);
    // The heading that travelled with "a" is gone once it is no longer first.
    const moved = markFeedSections([feed[1], feed[2], feed[0]], 12);
    expect(moved.map((item) => item.sectionBreak ?? false)).toEqual([true, false, false]);
    expect(feed[0].sectionBreak).toBe(true);
  });

  it('features only a favorite or a watched performer, and nobody while personalization is off', () => {
    const directory = [
      { id: 'p-1', name: 'Never Watched' },
      { id: 'p-2', name: 'Watched' },
    ];
    const history = [{ performers: [{ id: 'p-2', name: 'Watched' }] }];
    expect(
      homepageStrongestPerformer({
        recommendationMode: 'local',
        personalHistory: history,
        performerList: directory,
      })
    ).toEqual({ id: 'p-2', name: 'Watched' });
    expect(
      homepageStrongestPerformer({
        recommendationMode: 'local',
        personalHistory: [{ performers: [{ id: 'p-9', name: 'Elsewhere' }] }],
        performerList: directory,
      })
    ).toBeNull();
    expect(
      homepageFeaturedPerformer({
        recommendationMode: 'off',
        favoritePerformers: [directory[0]],
        performerList: directory,
        strongestPerformer: null,
      })
    ).toBeNull();
  });

  it('reserves performer picks before discovery can take them', () => {
    const scene = (id: string, performer: string): Scene => ({
      id,
      title: id,
      libraryId: 'lib-1',
      performers: [{ id: performer, name: performer }],
      recommendationSources: ['exploration'],
    });
    const history: ViewingHistory[] = [
      { id: 'seen', title: 'Seen', viewedAt: NOW, performers: [{ id: 'ava', name: 'Ava' }] },
    ];
    const pool = [scene('s1', 'ava'), scene('s2', 'bea'), scene('s3', 'ava'), scene('seen', 'ava')];
    const feed = buildHomepageFeed([], [], pool, history, 100, 12, noFavorites, NOW, 'home-v1');
    expect(
      feed.filter((item) => item.feedReason.type === 'performer_pick').map((item) => item.id)
    ).toEqual(['s1', 's3']);
    expect(feed.map((item) => item.id)).not.toContain('seen');
  });

  it('breaks discovery hash ties by UTF-16 code units, not the locale', () => {
    // Both hash to 564555848 under home-v1; localeCompare would put the lower-case a first.
    expect(seededOrder([{ id: 'xailemKm-c' }, { id: 'xL3ygiNGqN' }], 'home-v1')).toEqual([
      { id: 'xL3ygiNGqN' },
      { id: 'xailemKm-c' },
    ]);
  });
});
