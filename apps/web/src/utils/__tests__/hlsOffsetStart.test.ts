import Hls, { Events, type Fragment } from 'hls.js';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { hlsStartPosition } from '../hlsStartPosition';

// The media playlist the server writes for a session that starts at 4 s: two gap
// segments cover 0-4 s on scene time, EXT-X-START points at the first real segment. (The
// init map is left out: hls.js would load it first, and the test asks which media segment.)
const MASTER = [
  '#EXTM3U',
  '#EXT-X-VERSION:7',
  '#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=320x180,CODECS="avc1.64000d"',
  'media.m3u8',
].join('\n');
const gappedMedia = (startSeconds: number) => {
  const lines = [
    '#EXTM3U',
    `#EXT-X-START:TIME-OFFSET=${startSeconds.toFixed(3)},PRECISE=YES`,
    '#EXT-X-VERSION:7',
    '#EXT-X-TARGETDURATION:2',
    '#EXT-X-MEDIA-SEQUENCE:0',
    '#EXT-X-PLAYLIST-TYPE:EVENT',
  ];
  for (let at = 0; at < startSeconds; at += 2) {
    lines.push('#EXTINF:2.000,', '#EXT-X-GAP', '/api/v1/playback-sessions/session-1/resources/gap');
  }
  for (let segment = 0; segment < 3; segment += 1) {
    lines.push('#EXTINF:2.000,', `segment-${segment}.m4s`);
  }
  lines.push('#EXT-X-ENDLIST');
  return lines.join('\n');
};

// A loader that answers playlists from memory and never answers media: the test only needs
// to see which fragment hls.js asks for first.
const playlistLoader = (media: string) =>
  class PlaylistLoader {
    context: unknown = null;
    stats = {
      aborted: false,
      loaded: 0,
      retry: 0,
      total: 0,
      chunkCount: 0,
      bwEstimate: 0,
      loading: { start: 0, first: 0, end: 0 },
      parsing: { start: 0, end: 0 },
      buffering: { start: 0, first: 0, end: 0 },
    };
    load(
      context: { url: string },
      _config: unknown,
      callbacks: {
        onSuccess: (response: unknown, stats: unknown, context: unknown, details: null) => void;
      }
    ) {
      this.context = context;
      const body = context.url.endsWith('master.m3u8')
        ? MASTER
        : context.url.endsWith('media.m3u8')
          ? media
          : null;
      if (body === null) return;
      const now = performance.now();
      this.stats.loading = { start: now, first: now, end: now };
      this.stats.loaded = this.stats.total = body.length;
      setTimeout(() =>
        callbacks.onSuccess({ url: context.url, data: body }, this.stats, context, null)
      );
    }
    abort() {}
    destroy() {}
  };

const players: Hls[] = [];
const firstFragment = (streamStart: number) =>
  new Promise<Fragment>((resolve, reject) => {
    const loader = playlistLoader(gappedMedia(streamStart));
    const hls = new Hls({
      enableWorker: false,
      startFragPrefetch: true,
      startPosition: hlsStartPosition(streamStart),
      loader: loader as unknown as typeof Hls.DefaultConfig.loader,
    });
    players.push(hls);
    hls.on(Events.FRAG_LOADING, (_event, data) => resolve(data.frag));
    hls.on(Events.ERROR, (_event, data) => {
      if (data.fatal) reject(new Error(data.details));
    });
    hls.loadSource('https://velvet.test/api/v1/playback-sessions/session-1/master.m3u8');
  });

describe('hls.js on a stream that starts later', () => {
  beforeEach(() => {
    // jsdom has no MSE; hls.js only asks whether the codecs are supported before it loads.
    vi.stubGlobal('MediaSource', { isTypeSupported: () => true });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    players.splice(0).forEach((hls) => hls.destroy());
  });

  it('loads the first real segment first, not the gaps before it', async () => {
    const fragment = await firstFragment(4);
    expect(fragment.gap).toBeFalsy();
    expect(fragment.start).toBe(4);
    expect(fragment.url).toContain('segment-0.m4s');
  });

  it('loads the first real segment of a stream that starts 30 minutes in', async () => {
    const fragment = await firstFragment(1800);
    expect(fragment.gap).toBeFalsy();
    expect(fragment.start).toBe(1800);
  });

  it('starts a stream from the beginning at 0, not at the live edge of its EVENT playlist', async () => {
    const fragment = await firstFragment(0);
    expect(fragment.start).toBe(0);
    expect(fragment.url).toContain('segment-0.m4s');
  });
});
