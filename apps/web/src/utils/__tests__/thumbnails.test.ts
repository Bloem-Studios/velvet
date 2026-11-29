import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

import {
  generateThumbnailsVtt,
  generateFallbackThumbnailsVtt,
  generateSpriteVtt,
  generateProxySpritevtt,
  rewriteThumbnailSpriteUrls,
  createBlobVttUrl,
  revokeThumbnailsVtt,
} from '../thumbnails';

// -------------------------------------------------------------------
// Test Infrastructure
//
// The thumbnail utilities build a text VTT string, hand it to `new Blob(…)`,
// then call `URL.createObjectURL(blob)`.  jsdom does not implement either of
// those globals properly for our purposes, so we:
//
//   1. Replace the global Blob with a thin recording shim that stores the
//      joined text content so our tests can assert on it.
//   2. Stub URL.createObjectURL / URL.revokeObjectURL.
// -------------------------------------------------------------------

/** Last VTT text captured by the Blob shim. */
let lastBlobText = '';
const MOCK_BLOB_URL = 'blob:http://localhost/mock-uuid';

// Keep a reference to the original Blob so we can restore it after each test.
const OriginalBlob = globalThis.Blob;

class BlobShim {
  private _text: string;
  type: string;

  constructor(parts: (string | BufferSource | Blob)[], opts?: BlobPropertyBag) {
    this._text = parts.map((p) => (typeof p === 'string' ? p : '')).join('');
    this.type = opts?.type ?? '';
    lastBlobText = this._text;
  }

  text() {
    return Promise.resolve(this._text);
  }
}

beforeEach(() => {
  lastBlobText = '';
  // Install the shim
  globalThis.Blob = BlobShim as unknown as typeof Blob;
  // Stub URL statics
  vi.stubGlobal('URL', {
    createObjectURL: vi.fn().mockReturnValue(MOCK_BLOB_URL),
    revokeObjectURL: vi.fn(),
  });
});

afterEach(() => {
  // Restore the original Blob
  globalThis.Blob = OriginalBlob;
  vi.unstubAllGlobals();
});

const cueCount = () => (lastBlobText.match(/-->/g) || []).length;

describe('generateThumbnailsVtt', () => {
  it.each([
    ['', 60],
    ['scene-1', 0],
    ['scene-1', -10],
  ])('returns an empty string for scene %j and duration %d', (sceneId, duration) => {
    expect(generateThumbnailsVtt(sceneId, duration)).toBe('');
  });

  it('builds a blob URL for a WEBVTT track with one screenshot cue per 10 seconds', () => {
    expect(generateThumbnailsVtt('abc123', 30)).toBe(MOCK_BLOB_URL);
    expect(URL.createObjectURL).toHaveBeenCalledOnce();
    expect(lastBlobText).toMatch(/^WEBVTT/);
    expect(cueCount()).toBe(3);
    expect(lastBlobText).toContain('00:00:00.000 --> 00:00:10.000');
    expect(lastBlobText).toContain('/media/scene/abc123/screenshot?t=0');
    expect(lastBlobText).toContain('/media/scene/abc123/screenshot?t=10');
  });

  it('rounds the cue count up and clamps the last cue to the duration', () => {
    generateThumbnailsVtt('scene-1', 25);
    expect(cueCount()).toBe(3);
    generateThumbnailsVtt('scene-1', 15);
    expect(lastBlobText).toContain('00:00:10.000 --> 00:00:15.000');
    expect(lastBlobText).not.toContain('00:00:10.000 --> 00:00:20.000');
  });

  it('formats timestamps beyond one hour', () => {
    generateThumbnailsVtt('scene-1', 3605);
    expect(lastBlobText).toContain('01:00:00.000 --> 01:00:05.000');
  });
});

describe('generateFallbackThumbnailsVtt', () => {
  it('returns an empty string without a poster URL', () => {
    expect(generateFallbackThumbnailsVtt('')).toBe('');
  });

  it('builds one full-range cue showing the poster', () => {
    expect(generateFallbackThumbnailsVtt('/media/images/poster.jpg')).toBe(MOCK_BLOB_URL);
    expect(URL.createObjectURL).toHaveBeenCalledOnce();
    expect(lastBlobText).toMatch(/^WEBVTT/);
    expect(cueCount()).toBe(1);
    expect(lastBlobText).toContain('00:00:00.000 --> 99:59:59.999');
    expect(lastBlobText).toContain('/media/images/poster.jpg');
  });
});

describe('generateSpriteVtt', () => {
  it.each([
    ['', 60],
    ['/sprite.jpg', 0],
    ['/sprite.jpg', -5],
  ])('returns an empty string for sprite %j and duration %d', (spriteUrl, duration) => {
    expect(generateSpriteVtt(spriteUrl, duration)).toBe('');
  });

  it('builds a WEBVTT track with one cue per 10 seconds, clamped to the duration', () => {
    expect(generateSpriteVtt('/sprite.jpg', 30)).toBe(MOCK_BLOB_URL);
    expect(lastBlobText).toMatch(/^WEBVTT/);
    expect(cueCount()).toBe(3);
    generateSpriteVtt('/sprite.jpg', 15);
    expect(lastBlobText).toContain('00:00:10.000 --> 00:00:15.000');
  });

  it.each([
    [10, '0,0'],
    [20, '160,0'],
    [110, '0,90'],
    [120, '160,90'],
  ])('lays 160x90 tiles out ten per row (duration %d reaches %s)', (duration, xy) => {
    generateSpriteVtt('/sprite.jpg', duration);
    expect(lastBlobText).toContain(`/sprite.jpg#xywh=${xy},160,90`);
  });
});

describe('generateProxySpritevtt', () => {
  it.each([
    ['', 60],
    ['scene-1', 0],
  ])('returns an empty string for scene %j and duration %d', (sceneId, duration) => {
    expect(generateProxySpritevtt(sceneId, duration)).toBe('');
  });

  it('uses the proxied sprite URL for the scene', () => {
    expect(generateProxySpritevtt('scene-1', 30)).toBe(MOCK_BLOB_URL);
    expect(lastBlobText).toContain('/media/scene/scene-1_sprite.jpg#xywh=0,0,160,90');
  });
});

describe('rewriteThumbnailSpriteUrls', () => {
  const vtt = (ref: string) => `WEBVTT\n\n00:00:00.000 --> 00:00:10.000\n${ref}\n`;

  it('prefixes relative sprite refs once', () => {
    expect(
      rewriteThumbnailSpriteUrls(vtt('49f6715450182f35_sprite.jpg#xywh=0,0,160,90'))
    ).toContain('/media/scene/49f6715450182f35_sprite.jpg#xywh=0,0,160,90');
    const proxied = vtt('/media/scene/49f6715450182f35_sprite.jpg#xywh=0,0,160,90');
    expect(rewriteThumbnailSpriteUrls(proxied)).toBe(proxied);
  });
});

describe('createBlobVttUrl', () => {
  it('returns a blob URL for rewritten VTT content', () => {
    expect(createBlobVttUrl('WEBVTT\n\n')).toBe(MOCK_BLOB_URL);
  });
});

describe('revokeThumbnailsVtt', () => {
  it('revokes blob URLs exactly once', () => {
    revokeThumbnailsVtt('blob:http://localhost/some-id');
    expect(URL.revokeObjectURL).toHaveBeenCalledOnce();
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:http://localhost/some-id');
  });

  it.each(['/media/scene/1/screenshot?t=0', '', 'http://example.com/sprite.jpg'])(
    'leaves %j alone',
    (url) => {
      expect(() => revokeThumbnailsVtt(url)).not.toThrow();
      expect(URL.revokeObjectURL).not.toHaveBeenCalled();
    }
  );
});
