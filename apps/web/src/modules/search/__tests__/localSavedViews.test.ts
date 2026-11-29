// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  loadCatalogSavedViews,
  saveCatalogSavedViews,
  SAVED_VIEW_CONTRACT_VERSION,
  upsertCatalogSavedView,
  type CatalogSavedView,
} from '../localSavedViews';

const memoryStorage = (): Storage => {
  const values = new Map<string, string>();
  return {
    get length() {
      return values.size;
    },
    clear: () => values.clear(),
    getItem: (key) => values.get(key) ?? null,
    key: (index) => [...values.keys()][index] ?? null,
    removeItem: (key) => values.delete(key),
    setItem: (key, value) => values.set(key, value),
  };
};

const view: CatalogSavedView = {
  id: 'view-1',
  name: 'Scenes',
  libraryId: 'library-1',
  isDefault: true,
  query: { query: 'noir', kinds: ['scene'], sort: 'name', direction: 'asc' },
};

describe('local catalog saved views', () => {
  it('survives a storage reload without server persistence', () => {
    const storage = memoryStorage();
    saveCatalogSavedViews([view], storage);
    expect(loadCatalogSavedViews(storage)).toEqual([view]);
  });

  it('rejects incompatible and malformed contracts safely', () => {
    const storage = memoryStorage();
    storage.setItem(
      'velvet.catalog-saved-views',
      JSON.stringify({
        version: SAVED_VIEW_CONTRACT_VERSION + 1,
        views: [view],
      })
    );
    expect(loadCatalogSavedViews(storage)).toEqual([]);
    storage.setItem(
      'velvet.catalog-saved-views',
      JSON.stringify({
        version: SAVED_VIEW_CONTRACT_VERSION,
        views: [{ ...view, query: { targetId: 'not-a-uuid', kinds: ['scene'] } }],
      })
    );
    expect(loadCatalogSavedViews(storage)).toEqual([]);
    storage.setItem('velvet.catalog-saved-views', '{not-json');
    expect(loadCatalogSavedViews(storage)).toEqual([]);
    storage.setItem(
      'velvet.catalog-saved-views',
      JSON.stringify({
        version: SAVED_VIEW_CONTRACT_VERSION,
        views: [{ ...view, query: { query: { unsafe: true }, queryMode: 'regex' } }],
      })
    );
    expect(loadCatalogSavedViews(storage)).toEqual([]);
  });

  it('keeps only one default per library', () => {
    const next = upsertCatalogSavedView([view], {
      ...view,
      id: 'view-2',
      name: 'Performers',
      isDefault: true,
      query: { kinds: ['performer'] },
    });
    expect(next.filter((item) => item.isDefault)).toHaveLength(1);
    expect(next.find((item) => item.id === 'view-2')?.isDefault).toBe(true);
  });

  it('reports browser storage failures without throwing', () => {
    const storage = memoryStorage();
    storage.setItem = () => {
      throw new DOMException('quota');
    };
    expect(saveCatalogSavedViews([view], storage)).toBe(false);
  });
});
