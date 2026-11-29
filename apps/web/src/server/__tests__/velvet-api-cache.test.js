import { describe, expect, it } from 'vitest';

import { createVelvetApiCache, isCacheableCatalogRead } from '../velvet-api-cache.js';

const memoryStore = () => {
  const values = new Map();
  return {
    get: async (key) => values.get(key) ?? null,
    set: async (key, value) => {
      values.set(key, value);
      return true;
    },
    incr: async (key) => {
      const next = Number(values.get(key) ?? 0) + 1;
      values.set(key, next);
      return next;
    },
  };
};

const directory = '/api/v1/libraries/library-1/entity-directory';

// The entity directory is never held in the gateway: Core caches every read against
// its catalog change generation and revalidates with ETags; see entity-directory-gateway.test.js.
describe('Velvet API catalog cache', () => {
  it('never caches an entity directory read, whole, limited or summary', () => {
    for (const query of [
      '?kind=performer',
      '?kind=performer&category=straight',
      '?limit=1&kind=performer',
      '?kind=performer&limit=500',
      '?xlimit=1',
    ]) {
      expect(isCacheableCatalogRead({ method: 'GET', originalUrl: directory + query })).toBe(false);
      expect(
        isCacheableCatalogRead({ method: 'GET', originalUrl: `${directory}/summary${query}` })
      ).toBe(false);
    }
  });

  it('keeps caching other shared catalog reads', async () => {
    const cache = createVelvetApiCache({ store: memoryStore() });
    let loads = 0;
    const load = async () => {
      loads += 1;
      return { status: 200, contentType: 'application/json', body: Buffer.from('{}') };
    };
    const entities = '/api/v1/libraries/library-1/entities?kind=tag';
    expect(isCacheableCatalogRead({ method: 'GET', originalUrl: entities })).toBe(true);
    for (let index = 0; index < 2; index += 1) {
      await cache.getOrLoad(
        {
          request: { method: 'GET', originalUrl: entities, headers: {} },
          authorization: 'Bearer viewer',
        },
        load
      );
    }
    expect(loads).toBe(1);
  });
});
