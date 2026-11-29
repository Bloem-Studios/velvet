import { describe, expect, it } from 'vitest';
import { hasProviderIdDetails, uniqueProviderAliases } from '../providerAliases';

describe('provider aliases', () => {
  it('keeps one entry per ID, preferring the one Core described', () => {
    expect(
      uniqueProviderAliases([
        { namespace: 'stash-box:stashdb.org:performer', externalId: 'a' },
        { namespace: 'stashdb', externalId: 'a', status: 'current', name: 'A' },
        { namespace: 'stashdb', externalId: 'b' },
      ])
    ).toEqual([
      { namespace: 'stashdb', externalId: 'a', status: 'current', name: 'A' },
      { namespace: 'stashdb', externalId: 'b' },
    ]);
  });

  it('reports whether Core described any ID', () => {
    expect(hasProviderIdDetails([{ namespace: 'stashdb', externalId: 'a' }])).toBe(false);
    expect(
      hasProviderIdDetails([{ namespace: 'stashdb', externalId: 'a', status: 'unknown' }])
    ).toBe(true);
  });
});
