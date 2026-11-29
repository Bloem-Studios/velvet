import { describe, expect, it } from 'vitest';

import { getProxyPath } from '../media';

describe('getProxyPath', () => {
  // ─── null / invalid inputs ────────────────────────────────────

  it('returns null for undefined', () => {
    expect(getProxyPath(undefined)).toBeNull();
  });

  it('returns null for null', () => {
    expect(getProxyPath(null)).toBeNull();
  });

  it('returns null for empty string', () => {
    expect(getProxyPath('')).toBeNull();
  });

  it('returns null for whitespace-only string', () => {
    expect(getProxyPath('   ')).toBeNull();
  });

  it('returns null for bare numeric id strings', () => {
    expect(getProxyPath('123')).toBeNull();
    expect(getProxyPath('0')).toBeNull();
    expect(getProxyPath('9999')).toBeNull();
  });

  it('returns null for entity/id path patterns without leading slash', () => {
    expect(getProxyPath('scene/42')).toBeNull();
    expect(getProxyPath('performer/9')).toBeNull();
    expect(getProxyPath('studio/1')).toBeNull();
  });

  it('returns null for entity/id path patterns with leading slash', () => {
    expect(getProxyPath('/performer/9')).toBeNull();
    expect(getProxyPath('/scene/42')).toBeNull();
    expect(getProxyPath('/studio/1')).toBeNull();
  });

  // ─── relative paths ───────────────────────────────────────────

  it('prefixes a relative path (no leading slash) with /media/', () => {
    expect(getProxyPath('images/poster.jpg')).toBe('/media/images/poster.jpg');
  });

  it('prefixes a relative path (with leading slash) with /media', () => {
    expect(getProxyPath('/images/poster.jpg')).toBe('/media/images/poster.jpg');
  });

  it('does not double-prefix a path already starting with /media/', () => {
    expect(getProxyPath('/media/images/poster.jpg')).toBe('/media/images/poster.jpg');
  });

  it('handles deep relative paths with query strings', () => {
    expect(getProxyPath('/thumbs/2024/01/scene.jpg?t=99')).toBe(
      '/media/thumbs/2024/01/scene.jpg?t=99'
    );
  });

  // ─── absolute http/https URLs ─────────────────────────────────

  it('converts an absolute https URL by extracting path and prepending /media', () => {
    expect(getProxyPath('https://stash.example.com/scenes/1/screenshot.jpg')).toBe(
      '/media/scenes/1/screenshot.jpg'
    );
  });

  it('converts an absolute http URL the same as https', () => {
    expect(getProxyPath('http://stash.internal/images/thumb.jpg')).toBe('/media/images/thumb.jpg');
  });

  it('strips apikey query param from absolute URL and keeps other params', () => {
    expect(
      getProxyPath('https://stash.example.com/scenes/1/screenshot.jpg?apikey=secret&t=123')
    ).toBe('/media/scenes/1/screenshot.jpg?t=123');
  });

  it('strips apikey when it is the only query param, producing a clean path', () => {
    expect(getProxyPath('https://stash.example.com/scenes/1/screenshot.jpg?apikey=topsecret')).toBe(
      '/media/scenes/1/screenshot.jpg'
    );
  });

  it('preserves multiple non-apikey query params after stripping apikey', () => {
    const result = getProxyPath(
      'https://stash.example.com/stream.mp4?apikey=abc&quality=high&t=456'
    );
    expect(result).toBe('/media/stream.mp4?quality=high&t=456');
  });

  it('returns null for an absolute URL whose pathname is just a numeric id', () => {
    expect(getProxyPath('https://stash.example.com/12345')).toBeNull();
  });

  it('returns null for an absolute URL whose pathname is an entity/id pattern', () => {
    expect(getProxyPath('https://stash.example.com/scene/42')).toBeNull();
  });

  it('returns null for an absolute URL with only the root path "/"', () => {
    expect(getProxyPath('https://stash.example.com/')).toBeNull();
  });
});
