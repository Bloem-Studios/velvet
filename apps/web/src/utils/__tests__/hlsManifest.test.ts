// @vitest-environment node
import { describe, expect, it } from 'vitest';
import {
  appendSafeMediaQueryParams,
  rewriteProxyHlsManifest,
} from '../../../src/server/hls-manifest.js';

describe('rewriteProxyHlsManifest', () => {
  it('rewrites Stash absolute scene segment paths to media proxy paths', () => {
    const manifest = [
      '#EXTM3U',
      '#EXT-X-PLAYLIST-TYPE:VOD',
      '#EXTINF:2.000000,',
      '/scene/32041/stream.m3u8/0.ts?apikey=secret&resolution=LOW',
      '#EXTINF:2.000000,',
      '/scene/32041/stream.m3u8/1.ts?apikey=secret&resolution=LOW',
      '#EXT-X-ENDLIST',
      '',
    ].join('\n');

    expect(rewriteProxyHlsManifest(manifest)).toBe(
      [
        '#EXTM3U',
        '#EXT-X-PLAYLIST-TYPE:VOD',
        '#EXTINF:2.000000,',
        '/media/scene/32041/stream.m3u8/0.ts?resolution=LOW',
        '#EXTINF:2.000000,',
        '/media/scene/32041/stream.m3u8/1.ts?resolution=LOW',
        '#EXT-X-ENDLIST',
        '',
      ].join('\n')
    );
  });

  it('leaves comments and already proxied paths alone', () => {
    const manifest = [
      '#EXTM3U',
      '#EXT-X-MAP:URI="/scene/32041/init.mp4"',
      '/media/scene/32041/stream.m3u8/0.ts',
      'relative-segment.ts',
    ].join('\n');

    expect(rewriteProxyHlsManifest(manifest)).toBe(manifest);
  });

  it('preserves Stash file path selectors while stripping API keys', () => {
    const manifest = [
      '#EXTM3U',
      '#EXTINF:2.000000,',
      '/scene/32041/stream.m3u8/0.ts?path=%2Fdata%2Fscenes%2Fclip%204k.mp4&resolution=FULL_HD&apikey=secret',
    ].join('\n');

    expect(rewriteProxyHlsManifest(manifest)).toBe(
      [
        '#EXTM3U',
        '#EXTINF:2.000000,',
        '/media/scene/32041/stream.m3u8/0.ts?path=%2Fdata%2Fscenes%2Fclip+4k.mp4&resolution=FULL_HD',
      ].join('\n')
    );
  });

  it('adds a validated file path selector to rewritten segment URLs when Stash omits it', () => {
    const manifest = [
      '#EXTM3U',
      '#EXTINF:2.000000,',
      '/scene/32041/stream.m3u8/0.ts?apikey=secret&resolution=FULL_HD',
    ].join('\n');

    expect(
      rewriteProxyHlsManifest(manifest, {
        path: '/data/scenes/clip 4k.mp4',
        resolution: 'FULL_HD',
      })
    ).toBe(
      [
        '#EXTM3U',
        '#EXTINF:2.000000,',
        '/media/scene/32041/stream.m3u8/0.ts?resolution=FULL_HD&path=%2Fdata%2Fscenes%2Fclip+4k.mp4',
      ].join('\n')
    );
  });

  it('does not forward file path selectors unless they were validated', () => {
    const url = new URL('https://stash.example/scene/32041/stream.m3u8/0.ts');

    appendSafeMediaQueryParams(url, {
      apikey: 'secret',
      path: '/data/scenes/clip 4k.mp4',
      resolution: 'FULL_HD',
    });

    expect(url.toString()).toBe(
      'https://stash.example/scene/32041/stream.m3u8/0.ts?resolution=FULL_HD'
    );
  });

  it('forwards a file path selector after validation', () => {
    const url = new URL('https://stash.example/scene/32041/stream.m3u8/0.ts');

    appendSafeMediaQueryParams(
      url,
      {
        apikey: 'secret',
        path: '/data/scenes/clip 4k.mp4',
        resolution: 'FULL_HD',
      },
      '/data/scenes/clip 4k.mp4'
    );

    expect(url.toString()).toBe(
      'https://stash.example/scene/32041/stream.m3u8/0.ts?path=%2Fdata%2Fscenes%2Fclip+4k.mp4&resolution=FULL_HD'
    );
  });
});
