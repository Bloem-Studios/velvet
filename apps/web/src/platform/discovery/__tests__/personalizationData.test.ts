// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  addFavoriteToData,
  getFavoriteSceneIds,
  hasFavoritesData,
  normalizeFavoritesData,
  removeFavoriteFromData,
} from '../personalizationData';

describe('personalizationData', () => {
  it('normalizes legacy scene-array favorites into the current record shape', () => {
    expect(normalizeFavoritesData([{ id: '1', title: 'Legacy', addedAt: 1 }])).toEqual({
      scenes: [{ id: '1', title: 'Legacy', addedAt: 1 }],
      performers: [],
      studios: [],
      tags: [],
    });
  });

  it('adds and removes favorites without duplicating records', () => {
    const first = addFavoriteToData(null, { id: '1', title: 'Scene One' }, 'scenes', 123);
    const duplicate = addFavoriteToData(
      first.favorites,
      { id: '1', title: 'Scene One' },
      'scenes',
      456
    );
    const removed = removeFavoriteFromData(duplicate.favorites, '1', 'scenes');

    expect(first.changed).toBe(true);
    expect(first.favorites.scenes).toMatchObject([{ id: '1', title: 'Scene One', addedAt: 123 }]);
    expect(duplicate.changed).toBe(false);
    expect(removed.scenes).toEqual([]);
  });

  it('centralizes favorite scene id and data-presence checks', () => {
    const favorites = {
      scenes: [{ id: 'scene-1', title: 'Scene One', addedAt: 1 }],
      performers: [],
      studios: [],
      tags: [],
    };

    expect(hasFavoritesData(favorites)).toBe(true);
    expect(getFavoriteSceneIds(favorites)).toEqual(new Set(['scene-1']));
    expect(hasFavoritesData(null)).toBe(false);
  });
});
