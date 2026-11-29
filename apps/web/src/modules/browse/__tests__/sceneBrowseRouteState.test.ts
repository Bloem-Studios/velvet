// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest';

describe('Scenes browse route state', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.resetModules();
  });

  it('parses route search params into normalized scene browse state', async () => {
    const { parseScenesRouteSearch } = await import('../sceneBrowseRouteState');

    const search = parseScenesRouteSearch({
      q: '  room  ',
      sort: 'title',
      dir: 'sideways',
      period: 'forever',
      length: 'short',
      performers: 'performer-1,performer-2',
      studios: ['studio-1', 'studio-2'],
      tags: 'tag-1,tag-2',
      tag: 'legacy-tag',
      performerNames: 'Performer One,Performer Two',
      studioNames: 'Studio One,Studio Two',
      tagNames: 'Tag One,Tag Two',
      interactive: 'true',
    });

    expect(search).toEqual({
      query: 'room',
      sort: 'title',
      dir: 'DESC',
      period: 'all',
      length: 'short',
      performers: ['performer-1', 'performer-2'],
      studios: ['studio-1', 'studio-2'],
      tags: ['tag-1', 'tag-2', 'legacy-tag'],
      featuredCategory: '',
      interactive: true,
    });
  });

  it('writes canonical tags while preserving display-only route hints', async () => {
    const { createScenesRouteSearchParams } = await import('../sceneBrowseRouteState');

    const next = createScenesRouteSearchParams(
      new URLSearchParams(
        'q=room&tag=legacy-tag&performers=performer-1&performerNames=Performer%20One'
      ),
      { sort: 'title' }
    );

    expect(next.get('q')).toBe('room');
    expect(next.get('sort')).toBe('title');
    expect(next.get('tags')).toBe('legacy-tag');
    expect(next.get('tag')).toBeNull();
    expect(next.get('performers')).toBe('performer-1');
    expect(next.get('performerNames')).toBe('Performer One');

    const cleared = createScenesRouteSearchParams(next, { tags: '', tagNames: '' });

    expect(cleared.get('tags')).toBeNull();
    expect(cleared.get('tag')).toBeNull();
    expect(cleared.get('tagNames')).toBeNull();
  });
});
