// @vitest-environment node
import { afterEach, describe, expect, it } from 'vitest';
import { i18n } from '@lingui/core';
import { formatShortDate } from '../formatting';

describe('formatting helpers', () => {
  afterEach(() => {
    i18n.activate('en');
  });

  it('formats short dates with Intl instead of inline toLocaleDateString options per component', () => {
    expect(formatShortDate('2026-03-23T00:00:00.000Z', 'en-US')).toBe('Mar 23, 2026');
  });

  it('formats dates in the app language when no locale is passed', () => {
    i18n.load('de', {});
    i18n.activate('de');

    expect(formatShortDate('2026-03-23T00:00:00.000Z')).toBe('23. März 2026');
  });
});
