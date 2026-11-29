import { describe, expect, it } from 'vitest';

import {
  captureSavedSearch,
  defaultSavedSearchName,
  restoreSavedSearch,
} from '../savedSearchState';

const sceneSettings = {
  contentCategory: 'gay',
  vrFilter: 'vr-only',
  watchedSceneVisibility: 'hide',
} as const;

describe('saved search state', () => {
  it('saves exactly what the scenes URL encodes, without paging, plus the settings the page reads', () => {
    const captured = captureSavedSearch(
      'scenes',
      {
        q: 'beach',
        sort: 'duration',
        dir: 'ASC',
        tags: 'tag-1,tag-2',
        studios: 'studio-1',
        interactive: 'true',
        length: 'long',
        cursor: 'opaque-cursor',
        page: '3',
        empty: '',
        missing: undefined,
      },
      sceneSettings
    );
    expect(captured).toEqual({
      page: 'scenes',
      query: 'beach',
      filters: {
        contentCategory: 'gay',
        dir: 'ASC',
        interactive: 'true',
        length: 'long',
        sort: 'duration',
        studios: 'studio-1',
        tags: 'tag-1,tag-2',
        vrFilter: 'vr-only',
        watchedSceneVisibility: 'hide',
      },
    });
  });

  it('keeps a performer search with its category and video choice, not the scene-only settings', () => {
    expect(
      captureSavedSearch(
        'performers',
        { letter: 'A', gender: 'female', sort: 'sceneCount' },
        sceneSettings
      )
    ).toEqual({
      page: 'performers',
      query: '',
      filters: {
        contentCategory: 'gay',
        gender: 'female',
        letter: 'A',
        sort: 'sceneCount',
        vrFilter: 'vr-only',
      },
    });
  });

  it('reopens the same page: URL search, search text and settings', () => {
    const search = { q: 'beach', sort: 'duration', dir: 'ASC', tags: 'tag-1,tag-2', page: '2' };
    const saved = captureSavedSearch('scenes', search, sceneSettings);
    expect(restoreSavedSearch(saved)).toEqual({
      to: '/scenes',
      search: { q: 'beach', sort: 'duration', dir: 'ASC', tags: 'tag-1,tag-2' },
      settings: sceneSettings,
    });
  });

  it('reopens a search saved by another client: list values join, unknown settings are ignored', () => {
    expect(
      restoreSavedSearch({
        page: 'scenes',
        query: '',
        filters: { tags: ['tag-1', 'tag-2'], vrFilter: 'sideways', contentCategory: 'straight' },
      })
    ).toEqual({
      to: '/scenes',
      search: { tags: 'tag-1,tag-2' },
      settings: { contentCategory: 'straight' },
    });
    expect(
      restoreSavedSearch({ page: 'performers', query: 'ada', filters: { vrFilter: 'vr-only' } })
    ).toEqual({ to: '/performers', search: { q: 'ada' }, settings: { vrFilter: 'vr-only' } });
  });

  it('names a search readably from what it holds', () => {
    expect(
      defaultSavedSearchName(
        captureSavedSearch('scenes', { q: 'beach', tags: 'a,b' }, sceneSettings),
        ['Outdoor', 'Summer']
      )
    ).toBe('“beach” · Gay · VR · Outdoor, Summer');
    expect(
      defaultSavedSearchName(
        captureSavedSearch(
          'scenes',
          { tags: 'a,b,c' },
          { ...sceneSettings, contentCategory: 'all', vrFilter: 'no-vr' }
        ),
        []
      )
    ).toBe('Flat · 3 tags');
    expect(
      defaultSavedSearchName(
        captureSavedSearch('scenes', {}, { contentCategory: 'all', vrFilter: 'all' }),
        []
      )
    ).toBe('All scenes');
    expect(defaultSavedSearchName(captureSavedSearch('performers', { letter: 'B' }, {}), [])).toBe(
      'Performers · B'
    );
    expect(
      defaultSavedSearchName(captureSavedSearch('performers', { letter: 'B' }, sceneSettings), [])
    ).toBe('Performers · Gay · VR · B');
    expect(
      defaultSavedSearchName(captureSavedSearch('performers', { q: 'x'.repeat(300) }, {}), [])
        .length
    ).toBe(200);
  });
});
