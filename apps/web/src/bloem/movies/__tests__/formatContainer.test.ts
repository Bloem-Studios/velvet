import { describe, expect, it } from 'vitest';

import { formatContainer } from '../formatContainer';

describe('formatContainer', () => {
  it('names the familiar format for a probe demuxer list', () => {
    expect(formatContainer('mov,mp4,m4a,3gp,3g2,mj2')).toBe('MP4');
    expect(formatContainer('matroska,webm')).toBe('MKV');
    expect(formatContainer('webm')).toBe('WebM');
    expect(formatContainer('avi')).toBe('AVI');
    expect(formatContainer('mpegts')).toBe('MPEG-TS');
    expect(formatContainer('asf')).toBe('WMV');
    expect(formatContainer('MP4')).toBe('MP4');
  });

  it('falls back to the first format uppercased', () => {
    expect(formatContainer('nut,foo')).toBe('NUT');
    expect(formatContainer(' wtv ')).toBe('WTV');
  });

  it('is empty when unknown', () => {
    expect(formatContainer('')).toBe('');
    expect(formatContainer(undefined)).toBe('');
    expect(formatContainer(null)).toBe('');
    expect(formatContainer(' , ')).toBe('');
  });
});
