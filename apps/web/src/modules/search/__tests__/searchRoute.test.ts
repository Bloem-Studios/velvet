// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { buildSearchUrl, getSearchTab } from '../searchRoute';

describe('searchRoute helpers', () => {
  it('builds stable search urls for shared search surfaces', () => {
    expect(buildSearchUrl('space opera')).toBe('/search?q=space+opera');
    expect(buildSearchUrl('space opera', 'studios', 3)).toBe(
      '/search?q=space+opera&tab=studios&page=3'
    );
  });

  it('normalizes invalid tabs to all', () => {
    expect(getSearchTab('performers')).toBe('performers');
    expect(getSearchTab('unknown')).toBe('all');
    expect(getSearchTab(null)).toBe('all');
  });
});
