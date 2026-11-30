import { describe, expect, it } from 'vitest';

import { formatRuntime } from '../formatRuntime';

describe('formatRuntime', () => {
  it('shows hours and zero-padded minutes', () => {
    expect(formatRuntime(3_780_000)).toBe('1h 03m');
    expect(formatRuntime(7_200_000)).toBe('2h 00m');
  });

  it('shows only minutes under an hour', () => {
    expect(formatRuntime(2_700_000)).toBe('45m');
  });

  it('is empty when the duration is unknown', () => {
    expect(formatRuntime(null)).toBe('');
    expect(formatRuntime(0)).toBe('');
    expect(formatRuntime(-5)).toBe('');
    expect(formatRuntime(Number.NaN)).toBe('');
  });
});
