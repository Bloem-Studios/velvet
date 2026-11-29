// @vitest-environment node
import { describe, expect, it } from 'vitest';

import type { RelationalMetadataClaim } from '../../platform/velvet/generated';
import { selectProfileClaims } from '../metadataClaims';

const claim = (overrides: Partial<RelationalMetadataClaim>): RelationalMetadataClaim => ({
  id: 'claim',
  field: 'birth_date',
  value: '1990-01-01',
  provider: 'provider',
  providerVersion: '1',
  evidence: {},
  confidence: 1,
  authority: 10,
  observedAt: '2026-08-10T12:00:00Z',
  status: 'eligible',
  expiredAt: null,
  ...overrides,
});

describe('selectProfileClaims', () => {
  it('never shows an expired claim, however highly it ranks', () => {
    const selected = selectProfileClaims([
      claim({
        id: 'expired',
        value: '1980-01-01',
        authority: 100,
        status: 'expired',
        expiredAt: '2026-07-15T09:30:01Z',
      }),
      claim({ id: 'live', value: '1990-01-01', authority: 10 }),
    ]);
    expect(selected.get('birth_date')?.id).toBe('live');
    expect(
      selectProfileClaims([claim({ status: 'expired', expiredAt: '2026-07-15T09:30:01Z' })]).has(
        'birth_date'
      )
    ).toBe(false);
  });

  it('keeps operator values that no library provider supplies', () => {
    const selected = selectProfileClaims([
      claim({ id: 'manual', provider: 'manual', authority: 100, status: 'no_provider' }),
      claim({ id: 'provider', authority: 10 }),
    ]);
    expect(selected.get('birth_date')?.id).toBe('manual');
  });
});
