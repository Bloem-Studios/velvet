// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  buildScenePlaybackSources,
  getPreferredSceneFileIndex,
  toHlsAutoSrc,
  withSceneFilePathQuery,
} from '../scenePlaybackSources';

describe('scenePlaybackSources', () => {
  it('builds file, HLS Auto, fixed HLS, active, and download sources in one interface', () => {
    const result = buildScenePlaybackSources({
      sceneId: 'scene-1',
      files: [
        { duration: 120, path: '/media/1080.mp4', height: 1080, video_codec: 'h264' },
        { duration: 120, path: '/media/2160.mp4', height: 2160, video_codec: 'h265' },
      ],
      sceneStreamFallback: '/scene/scene-1/stream',
      sceneStreams: [
        { url: '/scene/scene-1/stream.m3u8?resolution=ORIGINAL', label: 'HLS' },
        { url: '/scene/scene-1/stream.m3u8?resolution=ORIGINAL', label: 'Duplicate' },
      ],
      activeOptionIndex: 2,
      resolveProxyPath: (path) => `/proxy${path}`,
    });

    expect(result.versionOptions).toEqual([
      { label: '1080p H264', value: 0 },
      { label: '2160p H265', value: 1 },
      { label: 'HLS Auto', value: 2 },
      { label: 'HLS Original', value: 3 },
    ]);
    expect(result.activeStreamSrc).toBe(
      '/proxy/scene/scene-1/stream.m3u8?path=%2Fmedia%2F1080.mp4'
    );
    expect(result.activeDownloadSrc).toBe('/media/scene/scene-1/file?path=%2Fmedia%2F1080.mp4');
  });

  it('keeps a single file option when multi-file selection is not supported', () => {
    const result = buildScenePlaybackSources({
      sceneId: 'scene-1',
      files: [{ duration: 120 }, { duration: 120, path: '/media/2160.mp4', height: 2160 }],
      sceneStreamFallback: '/scene/scene-1/stream',
      sceneStreams: [],
      activeOptionIndex: 0,
      resolveProxyPath: (path) => `/proxy${path}`,
    });

    expect(result.playbackOptions).toEqual([
      { label: 'File 1', value: 0, kind: 'file', fileIndex: 0 },
    ]);
    expect(result.activeStreamSrc).toBe('/proxy/scene/scene-1/stream');
  });

  it('adds file path query values without dropping existing HLS query parameters or hashes', () => {
    expect(
      withSceneFilePathQuery('/scene/1/stream.m3u8?resolution=ORIGINAL#track', {
        duration: 120,
        path: '/file.mp4',
      })
    ).toBe('/scene/1/stream.m3u8?resolution=ORIGINAL&path=%2Ffile.mp4#track');
  });

  it('derives HLS Auto by removing only the resolution query parameter', () => {
    expect(toHlsAutoSrc('/scene/1/stream.m3u8?resolution=ORIGINAL&path=%2Ffile.mp4#track')).toBe(
      '/scene/1/stream.m3u8?path=%2Ffile.mp4#track'
    );
  });

  it('keeps explicit preferred file height ahead of Safari fallback', () => {
    expect(
      getPreferredSceneFileIndex(
        [
          { duration: 120, height: 2160, bit_rate: 8000000 },
          { duration: 120, height: 1080, bit_rate: 1000000 },
        ],
        'Mozilla/5.0 Version/17.4 Safari/605.1.15',
        2160
      )
    ).toBe(0);
  });
});
