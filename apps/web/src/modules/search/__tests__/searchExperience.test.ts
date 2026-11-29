import { describe, expect, it, vi } from 'vitest';

import { buildSearchUrl } from '../searchRoute';
import {
  executeSearchExperienceQuery,
  getSearchTabTypes,
  resolveSearchExperienceStateFromQuery,
} from '../searchExperience';
import * as searchClient from '../searchClient';

describe('searchExperience helpers', () => {
  it('resolves search state from URL params into a shared experience contract', () => {
    const params = new URLSearchParams('?q=vr&type=video&tab=performers&page=2');
    const state = resolveSearchExperienceStateFromQuery(params);

    expect(state).toEqual({
      query: 'vr',
      tab: 'performers',
      page: 2,
      queryUrl: '/search?q=vr&tab=performers&page=2',
    });
  });

  it('returns no-ops and tabs for all-results mode', () => {
    expect(resolveSearchExperienceStateFromQuery(new URLSearchParams('?q=space'))).toEqual({
      query: 'space',
      tab: 'all',
      page: 1,
      queryUrl: '/search?q=space',
    });
    expect(getSearchTabTypes('all')).toEqual(['scenes', 'performers', 'studios', 'tags']);
    expect(buildSearchUrl('space', 'all')).toBe('/search?q=space');
  });

  it('uses shared fetch contract for non-empty queries and blocks empty queries', async () => {
    const searchSpy = vi.spyOn(searchClient, 'fetchSearchResults');
    searchSpy.mockResolvedValue({ scenes: [], performers: [], studios: [], tags: [] });

    await expect(
      executeSearchExperienceQuery({
        query: 'vr',
        tab: 'performers',
        page: 3,
        itemsPerPage: 10,
      })
    ).resolves.toMatchObject({ scenes: [], performers: [], studios: [], tags: [] });
    expect(searchSpy).toHaveBeenCalledWith(
      {
        query: 'vr',
        types: ['performers'],
        limit: 10,
        page: 3,
      },
      {}
    );

    await expect(
      executeSearchExperienceQuery({
        query: '   ',
        tab: 'all',
      })
    ).resolves.toMatchObject({
      scenes: [],
      performers: [],
      studios: [],
      tags: [],
    });
  });
});
