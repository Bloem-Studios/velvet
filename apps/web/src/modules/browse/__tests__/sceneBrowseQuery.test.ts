// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  buildNamesParam,
  buildSceneBrowseFilter,
  buildSceneBrowseVariables,
  filterVisibleBrowseScenes,
  getBrowsePerPage,
  getReleasePeriodDate,
  getSceneGridClasses,
  getSelectedTagIdsFromSearchParams,
  getViewedSceneIdsFromHistory,
  normalizeLengthFilter,
  normalizeReleasePeriod,
} from '../sceneBrowseQuery';

describe('sceneBrowseQuery', () => {
  it('normalizes URL filters and selected tag params', () => {
    expect(normalizeReleasePeriod('week')).toBe('week');
    expect(normalizeReleasePeriod('later')).toBe('all');
    expect(normalizeLengthFilter('movie')).toBe('movie');
    expect(normalizeLengthFilter('giant')).toBe('all');

    const searchParams = new URLSearchParams('tags=a,b&tag=b&tagNames=Alpha');
    expect(getSelectedTagIdsFromSearchParams(searchParams)).toEqual(['a', 'b']);
    expect(buildNamesParam(['a', 'b'], { a: 'Alpha' })).toBe('');
    expect(buildNamesParam(['a', 'b'], { a: 'Alpha', b: 'Beta' })).toBe('Alpha,Beta');
  });

  it('derives paging, grid classes, and date filters', () => {
    const now = new Date('2026-05-12T18:30:00.000Z');

    // Core filters by content category, so a page is never over-fetched.
    expect(getBrowsePerPage('small')).toBe(30);
    expect(getBrowsePerPage('large')).toBe(20);
    expect(getSceneGridClasses('large')).toBe(
      'grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-3'
    );
    expect(getReleasePeriodDate('week', now)).toBe('2026-05-05');
    expect(getReleasePeriodDate('all', now)).toBeUndefined();
  });

  it('builds Stash scene filters and variables from browse state', () => {
    const sceneFilter = buildSceneBrowseFilter({
      selectedPerformers: ['p1', 'p2'],
      selectedStudios: ['s1'],
      selectedTags: [],
      releasePeriod: 'month',
      lengthFilter: 'medium',
      interactiveOnly: true,
      vrSceneFilter: {
        tags: { value: ['vr'], modifier: 'INCLUDES' },
      },
      now: new Date('2026-05-12T18:30:00.000Z'),
    });

    expect(sceneFilter).toMatchObject({
      performers: { value: ['p1', 'p2'], modifier: 'INCLUDES_ALL' },
      studios: { value: ['s1'], modifier: 'INCLUDES' },
      tags: { value: ['vr'], modifier: 'INCLUDES' },
      date: { value: '2026-04-12', modifier: 'GREATER_THAN' },
      duration: { value: 1200, modifier: 'GREATER_THAN' },
      interactive: true,
    });

    expect(
      buildSceneBrowseVariables({
        page: 2,
        perPage: 25,
        sortBy: 'date',
        direction: 'DESC',
        sceneFilter,
      })
    ).toEqual({
      filter: { page: 2, per_page: 25, sort: 'date', direction: 'DESC' },
      scene_filter: sceneFilter,
    });
  });

  it('adds watched history exclusions to browse query variables when hidden', () => {
    expect(
      buildSceneBrowseVariables({
        page: 1,
        perPage: 25,
        sortBy: 'date',
        direction: 'DESC',
        sceneFilter: { tags: { value: ['vr'], modifier: 'INCLUDES' } },
        watchedSceneIds: ['1', '2'],
        watchedSceneVisibility: 'hide',
      })
    ).toEqual({
      filter: { page: 1, per_page: 25, sort: 'date', direction: 'DESC' },
      scene_filter: {
        tags: { value: ['vr'], modifier: 'INCLUDES' },
        AND: {
          id: { value: 1, modifier: 'NOT_EQUALS' },
          AND: {
            id: { value: 2, modifier: 'NOT_EQUALS' },
          },
        },
      },
    });
  });

  it('filters visible scenes by viewed state, content, VR, and length', () => {
    const scenes = [
      { id: 'viewed', title: 'Viewed', files: [{ duration: 900 }], tags: [] },
      { id: 'short', title: 'Short', files: [{ duration: 900 }], tags: [] },
      {
        id: 'vr',
        title: 'VR',
        files: [{ duration: 800 }],
        tags: [{ id: 'vr', name: 'VR' }],
      },
      { id: 'long', title: 'Long', files: [{ duration: 1800 }], tags: [] },
    ] as any;

    expect(
      filterVisibleBrowseScenes({
        scenes,
        showViewed: false,
        viewedSceneIds: getViewedSceneIdsFromHistory([{ id: 'viewed' }]),
        vrFilter: 'no-vr',
        lengthFilter: 'short',
      }).map((scene) => scene.id)
    ).toEqual(['short']);
  });

  it('filters visible scenes by excluded studios, performers, and tags', () => {
    const scenes = [
      { id: 'studio-match', title: 'Studio', studio: { id: 'studio-1', name: 'Studio One' } },
      {
        id: 'performer-match',
        title: 'Performer',
        performers: [{ id: 'performer-1', name: 'Performer One' }],
      },
      { id: 'tag-match', title: 'Tag', tags: [{ id: 'tag-1', name: 'Tag One' }] },
      {
        id: 'visible',
        title: 'Visible',
        studio: { id: 'studio-2', name: 'Studio Two' },
        performers: [{ id: 'performer-2', name: 'Performer Two' }],
        tags: [{ id: 'tag-2', name: 'Tag Two' }],
      },
    ] as any;

    expect(
      filterVisibleBrowseScenes({
        scenes,
        showViewed: true,
        viewedSceneIds: new Set(),
        vrFilter: 'all',
        lengthFilter: 'all',
        excludedEntities: {
          studios: [{ id: 'studio-1', name: 'Studio One' }],
          performers: [{ id: 'performer-1', name: 'Performer One' }],
          tags: [{ id: 'tag-1', name: 'Tag One' }],
        },
      }).map((scene) => scene.id)
    ).toEqual(['visible']);
  });
});
