import { describe, expect, it } from 'vitest';

import { scanEta, scanRate } from '../scanRate';

const job = (overrides: Record<string, unknown> = {}) => ({
  phase: 'verifying' as const,
  observedFiles: 1000,
  hashedFiles: 300,
  unchangedFiles: 100,
  failedFiles: 0,
  ...overrides,
});

describe('scanRate', () => {
  it('test_scan_rate_from_samples', () => {
    const rate = scanRate([
      { at: 100_000, bytesHashed: 0, filesDone: 0 },
      { at: 110_000, bytesHashed: 11.4e9, filesDone: 50 },
    ]);
    expect(rate.bytesPerSecond).toBeCloseTo(1.14e9, 0);
    expect(rate.filesPerSecond).toBeCloseTo(5, 5);
  });

  it('uses only the last minute and is zero without two distinct times', () => {
    expect(scanRate([])).toEqual({ bytesPerSecond: 0, filesPerSecond: 0 });
    expect(scanRate([{ at: 1, bytesHashed: 5, filesDone: 5 }])).toEqual({
      bytesPerSecond: 0,
      filesPerSecond: 0,
    });
    expect(
      scanRate([
        { at: 5, bytesHashed: 0, filesDone: 0 },
        { at: 5, bytesHashed: 9, filesDone: 9 },
      ])
    ).toEqual({ bytesPerSecond: 0, filesPerSecond: 0 });
    const rate = scanRate([
      { at: 0, bytesHashed: 0, filesDone: 0 },
      { at: 100_000, bytesHashed: 1000, filesDone: 100 },
      { at: 110_000, bytesHashed: 2000, filesDone: 110 },
    ]);
    // The oldest sample within 60 s of the newest is at 100 s.
    expect(rate.bytesPerSecond).toBeCloseTo(100, 5);
    expect(rate.filesPerSecond).toBeCloseTo(1, 5);
  });
});

describe('scanEta', () => {
  it('test_eta_only_when_verifying', () => {
    const rate = { bytesPerSecond: 1, filesPerSecond: 10 };
    expect(scanEta(job(), rate)).toBe(60);
    for (const phase of ['queued', 'discovering', 'reconciling', 'complete'] as const) {
      expect(scanEta(job({ phase }), rate)).toBeNull();
    }
    expect(scanEta(job(), { bytesPerSecond: 1, filesPerSecond: 0 })).toBeNull();
    expect(scanEta(job({ hashedFiles: 1000 }), rate)).toBe(0);
  });
});
