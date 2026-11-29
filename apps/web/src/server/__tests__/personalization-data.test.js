import { describe, expect, it } from 'vitest';

import {
  addFavoriteScene,
  getFavoriteSceneIds,
  getFavoriteScenes,
  normalizeFavoritesData,
  removeFavoriteScene,
} from '../personalization-data.js';

describe('personalization-data server helpers', () => {
  it('normalizes legacy favorite scene arrays', () => {
    expect(getFavoriteScenes([{ id: '1' }])).toEqual([{ id: '1' }]);
    expect(normalizeFavoritesData(null)).toEqual({
      scenes: [],
      performers: [],
      studios: [],
      tags: [],
    });
  });

  it('adds and removes favorite scenes without duplicating', () => {
    const added = addFavoriteScene(null, '1', { title: 'Scene One' }, 123);
    const duplicate = addFavoriteScene(added, '1', { title: 'Scene One' }, 456);
    const removed = removeFavoriteScene(duplicate, '1');

    expect(added.scenes).toMatchObject([{ id: '1', title: 'Scene One', addedAt: 123 }]);
    expect(duplicate.scenes).toHaveLength(1);
    expect(removed.scenes).toEqual([]);
  });

  it('centralizes favorite scene id lookup for protocol adapters', () => {
    expect(getFavoriteSceneIds({ scenes: [{ id: '1' }, { id: '' }] })).toEqual(new Set(['1']));
  });
});
