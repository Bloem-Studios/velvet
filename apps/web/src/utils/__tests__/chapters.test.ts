// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { chaptersVtt, formatChapterTime } from '../chapters';

describe('chaptersVtt', () => {
  it('writes valid, non-overlapping chapter cues for the player', () => {
    expect(
      chaptersVtt(
        [
          { id: 'a', title: 'Opening\nscene', startTime: 0, endTime: 30 },
          { id: 'b', title: 'Next', startTime: 20 },
        ],
        40
      )
    ).toBe(
      'WEBVTT\n\n00:00:00.000 --> 00:00:20.000\nOpening scene\n\n' +
        '00:00:20.000 --> 00:00:40.000\nNext\n\n'
    );
  });
});

// ─── formatChapterTime ─────────────────────────────────────────

describe('formatChapterTime', () => {
  it('formats zero seconds as "0:00"', () => {
    expect(formatChapterTime(0)).toBe('0:00');
  });

  it('formats seconds under one minute as "m:ss"', () => {
    expect(formatChapterTime(5)).toBe('0:05');
    expect(formatChapterTime(59)).toBe('0:59');
  });

  it('formats exactly one minute as "1:00"', () => {
    expect(formatChapterTime(60)).toBe('1:00');
  });

  it('formats minutes and seconds without hours as "m:ss"', () => {
    expect(formatChapterTime(65)).toBe('1:05');
    expect(formatChapterTime(90)).toBe('1:30');
  });

  it('formats times over one hour as "h:mm:ss"', () => {
    expect(formatChapterTime(3661)).toBe('1:01:01');
    expect(formatChapterTime(3600)).toBe('1:00:00');
    expect(formatChapterTime(7322)).toBe('2:02:02');
  });

  it('zero-pads seconds and minutes to two digits', () => {
    expect(formatChapterTime(3601)).toBe('1:00:01');
    expect(formatChapterTime(61)).toBe('1:01');
  });

  it('truncates fractional seconds via Math.floor', () => {
    expect(formatChapterTime(65.9)).toBe('1:05');
  });
});
