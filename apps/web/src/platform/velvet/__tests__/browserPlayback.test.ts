import { afterEach, describe, expect, it, vi } from 'vitest';

import { browserPlaybackRequest } from '../browserPlayback';

describe('browserPlaybackRequest', () => {
  it('advertises WebVTT caption rendering through the canonical plan contract', () => {
    expect(browserPlaybackRequest().capabilities.subtitleFormats).toContain('webvtt');
  });
});

describe('browser decoder canvas', () => {
  afterEach(() => vi.unstubAllGlobals());
  it.each([{ width: 1280, height: 720, ratio: 1 }, { width: 7680, height: 4320, ratio: 2 }])(
    'keeps decoder limits independent of the window size: %j',
    ({ width, height, ratio }) => {
      vi.stubGlobal('screen', { width, height });
      vi.stubGlobal('devicePixelRatio', ratio);
      const request = browserPlaybackRequest('edition', 'presentation', 'rendition');
      expect(request.capabilities.maxWidth).toBe(4096);
      expect(request.capabilities.maxHeight).toBe(2160);
      expect(request).toMatchObject({ editionId: 'edition', presentationId: 'presentation', renditionId: 'rendition' });
    }
  );
});
