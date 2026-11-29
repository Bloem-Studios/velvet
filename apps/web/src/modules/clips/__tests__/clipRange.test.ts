import { describe, expect, it } from 'vitest';

import {
  clipRangeFromLoop,
  clipRangeFromSearch,
  clipRouteSearch,
  defaultClipName,
  formatClipRange,
  formatClipTime,
  isValidClipName,
  loopFromClip,
  MAXIMUM_CLIP_NAME_BYTES,
  validateSceneRouteSearch,
} from '../clipRange';

const bytes = (value: string) => new TextEncoder().encode(value).length;

describe('saved clip ranges and names', () => {
  it('reads a range as minutes and seconds, with hours from an hour on', () => {
    expect(formatClipTime(0)).toBe('0:00');
    expect(formatClipTime(754_999)).toBe('12:34');
    expect(formatClipTime(3_723_000)).toBe('1:02:03');
    expect(formatClipRange({ startMs: 754_000, endMs: 790_500 })).toBe('12:34–13:10');
  });

  it('names a new clip after its scene and range', () => {
    expect(defaultClipName('Beach day', { startMs: 754_000, endMs: 790_000 })).toBe(
      'Beach day 12:34–13:10'
    );
    expect(defaultClipName('  ', { startMs: 0, endMs: 5_000 })).toBe('0:00–0:05');
  });

  it('shortens a long title by whole characters to fit the byte bound, keeping the range', () => {
    const range = { startMs: 754_000, endMs: 790_000 };
    for (const title of ['A'.repeat(400), '夏'.repeat(150), '😀'.repeat(80)]) {
      const name = defaultClipName(title, range);
      expect(bytes(name)).toBeLessThanOrEqual(MAXIMUM_CLIP_NAME_BYTES);
      expect(name.endsWith('… 12:34–13:10')).toBe(true);
      expect(name).not.toContain('�');
      expect(isValidClipName(name)).toBe(true);
    }
  });

  it('bounds a typed name by its UTF-8 bytes, as Core counts them', () => {
    expect(isValidClipName('  ')).toBe(false);
    expect(isValidClipName('a'.repeat(200))).toBe(true);
    expect(isValidClipName('a'.repeat(201))).toBe(false);
    // 67 three-byte characters are 201 bytes, though only 67 characters long.
    expect(isValidClipName('夏'.repeat(66))).toBe(true);
    expect(isValidClipName('夏'.repeat(67))).toBe(false);
  });

  it('turns the A-B loop into whole milliseconds that end after they start', () => {
    expect(clipRangeFromLoop({ startSeconds: 12.0004, endSeconds: 24.5 })).toEqual({
      startMs: 12_000,
      endMs: 24_500,
    });
    expect(clipRangeFromLoop({ startSeconds: 1.0001, endSeconds: 1.0002 })).toEqual({
      startMs: 1_000,
      endMs: 1_001,
    });
    expect(clipRangeFromLoop({ startSeconds: 5, endSeconds: 5 })).toBeUndefined();
    expect(clipRangeFromLoop({ startSeconds: Number.NaN, endSeconds: 5 })).toBeUndefined();
    expect(loopFromClip({ startMs: 754_000, endMs: 790_500 })).toEqual({
      startSeconds: 754,
      endSeconds: 790.5,
    });
  });

  it('opens a clip with only its range in the URL, never its name', () => {
    const search = clipRouteSearch({ startMs: 754_000, endMs: 790_500 });
    expect(search).toEqual({ loopStart: 754_000, loopEnd: 790_500 });
    expect(Object.keys(search)).not.toContain('name');
    expect(clipRangeFromSearch(validateSceneRouteSearch(search))).toEqual({
      startMs: 754_000,
      endMs: 790_500,
    });
  });

  it('keeps a scene route range only when a clip could hold it', () => {
    expect(validateSceneRouteSearch({ loopStart: '754000', loopEnd: '790500' })).toEqual({
      loopStart: 754_000,
      loopEnd: 790_500,
    });
    for (const search of [
      {},
      { loopStart: 10 },
      { loopStart: 10, loopEnd: 10 },
      { loopStart: -1, loopEnd: 10 },
      { loopStart: 1.5, loopEnd: 10 },
      { loopStart: 0, loopEnd: 1_000_000_001 },
      { loopStart: 'a', loopEnd: 'b' },
      { loopStart: 0, loopEnd: 10, name: 'Private name' },
    ]) {
      const kept = validateSceneRouteSearch(search);
      expect(Object.keys(kept)).not.toContain('name');
      if ('name' in search) expect(kept).toEqual({ loopStart: 0, loopEnd: 10 });
      else expect(kept).toEqual({});
    }
  });
});
