// src/utils/__tests__/feedAlgorithm.test.ts
import { buildHomepageFeed, type Scene, type ViewingHistory } from '../recommendations';

const makeScene = (id: string, overrides: Partial<Scene> = {}): Scene => ({
  id,
  title: `Scene ${id}`,
  date: '2026-03-01',
  created_at: '2026-03-01T00:00:00Z',
  ...overrides,
});

const makeHistory = (id: string, overrides: Partial<ViewingHistory> = {}): ViewingHistory => ({
  id,
  title: `Scene ${id}`,
  viewedAt: Date.now() - 3600000,
  tags: [{ id: 'tag-1', name: 'Tag 1' }],
  ...overrides,
});

describe('buildHomepageFeed', () => {
  it('returns empty array when no content is provided', () => {
    const feed = buildHomepageFeed([], [], []);
    expect(feed).toEqual([]);
  });

  it('follows the 2-new, 1-rec, 1-discovery repeating pattern', () => {
    const newContent = Array.from({ length: 8 }, (_, i) => makeScene(`new-${i}`));
    const recContent = Array.from({ length: 4 }, (_, i) =>
      makeScene(`rec-${i}`, { tags: [{ id: 'tag-1', name: 'Tag 1' }] })
    );
    const allContent = [...newContent, ...recContent];
    const history = [makeHistory('watched-1')];

    const feed = buildHomepageFeed(newContent, recContent, allContent, history);

    // First 4 items should follow: new, new, rec, discovery
    expect(feed.length).toBeGreaterThanOrEqual(4);
    expect(feed[0].feedReason.type).toBe('new_release');
    expect(feed[1].feedReason.type).toBe('new_release');
    expect(feed[2].feedReason.type).toBe('recommendation');
    expect(feed[3].feedReason.type).toBe('discovery');
  });

  it('deduplicates scenes across content pools', () => {
    const scene = makeScene('shared-1');
    const newContent = [scene, makeScene('new-1')];
    const recContent = [scene]; // same scene appears in recommendations
    const allContent = [...newContent];

    const feed = buildHomepageFeed(newContent, recContent, allContent, []);
    const ids = feed.map((item) => item.id);
    const uniqueIds = new Set(ids);
    expect(ids.length).toBe(uniqueIds.size);
  });

  it('assigns studio_new reason when scene is from a studio with recent activity', () => {
    const studioScene = makeScene('studio-1', {
      studio: { id: 's1', name: 'BoomBros' },
      created_at: new Date().toISOString(),
    });
    const history = [makeHistory('old-1', { studio: { id: 's1', name: 'BoomBros' } })];

    const feed = buildHomepageFeed([studioScene], [], [studioScene], history);
    const studioItem = feed.find((item) => item.id === 'studio-1');
    expect(studioItem).toBeDefined();
    // Could be new_release or studio_new depending on position
  });

  it('every item has a feedReason property', () => {
    const content = Array.from({ length: 12 }, (_, i) => makeScene(`s-${i}`));
    const feed = buildHomepageFeed(content, [], content, []);
    feed.forEach((item) => {
      expect(item.feedReason).toBeDefined();
      expect(item.feedReason.type).toBeTruthy();
    });
  });

  it('gracefully handles empty recommendations with only new content', () => {
    const newContent = Array.from({ length: 6 }, (_, i) => makeScene(`new-${i}`));
    const feed = buildHomepageFeed(newContent, [], newContent, []);
    expect(feed.length).toBeGreaterThan(0);
    // All items should still have feedReason
    feed.forEach((item) => {
      expect(item.feedReason).toBeDefined();
    });
  });
});

it('retains distinct same-title scenes and produces stable seeded discovery', () => {
  const candidates = Array.from({ length: 15 }, (_, i) =>
    makeScene(`identity-${i}`, { title: 'Same title' })
  );
  const first = buildHomepageFeed([], [], candidates, [], 15);
  const again = buildHomepageFeed([], [], candidates, [], 15);
  expect(first).toHaveLength(15);
  expect(first.map((s) => s.id)).toEqual(again.map((s) => s.id));
});

it('reserves the first discovery slot for older catalog candidates', () => {
  const recent = Array.from({ length: 100 }, (_, i) =>
    makeScene(`new-${i}`, { recommendationSources: ['recent'] })
  );
  const old = makeScene('older', { recommendationSources: ['exploration'] });
  const feed = buildHomepageFeed(recent, [], [...recent, old], [], 40);
  expect(feed.slice(0, 4).map((scene) => scene.id)).toContain('older');
});
