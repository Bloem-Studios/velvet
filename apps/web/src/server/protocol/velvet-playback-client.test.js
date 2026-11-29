import { describe, expect, it, vi } from 'vitest';

import { createVelvetPlaybackClient, rewritePlaybackManifest } from './velvet-playback-client.js';

const sceneId = '22222222-2222-4222-8222-222222222222';
const sessionId = '33333333-3333-4333-8333-333333333333';

describe('Velvet protocol playback client', () => {
  it('creates one opaque plan and preserves the server decision', async () => {
    const fetchImpl = vi.fn(async (_url, init) => {
      expect(init).toMatchObject({ method: 'POST' });
      expect(JSON.parse(init.body)).toMatchObject({
        renditionId: 'rendition-1',
        capabilities: { containers: ['mp4'], allowTranscode: true },
      });
      return new Response(
        JSON.stringify({
          sceneId,
          rendition: { id: 'rendition-1' },
          intent: 'direct',
          sessionId,
          masterManifestUrl: `/api/v1/playback-sessions/${sessionId}/master.m3u8`,
        }),
        { status: 200, headers: { 'content-type': 'application/json' } }
      );
    });
    const client = createVelvetPlaybackClient({
      baseUrl: 'http://velvet-server:8080',
      token: 'catalog-secret',
      fetchImpl,
    });

    await expect(
      client.createPlan(sceneId, {
        renditionId: 'rendition-1',
        capabilities: { containers: ['mp4'], allowTranscode: true },
      })
    ).resolves.toMatchObject({ intent: 'direct', sessionId });
  });

  const manifest =
    '#EXTM3U\n/api/v1/playback-sessions/session-1/resources/resource-1\n' +
    '/api/v1/playback-sessions/session-1/resources/resource-2\n';

  it('rewrites every private HLS resource into the calling protocol’s namespace', () => {
    expect(rewritePlaybackManifest(manifest, '/deovr/')).toBe(
      '#EXTM3U\n/deovr/Playback/session-1/resources/resource-1\n' +
        '/deovr/Playback/session-1/resources/resource-2\n'
    );
    expect(rewritePlaybackManifest(manifest, '/emby', 'session-1.proof')).toBe(
      '#EXTM3U\n/emby/Playback/session-1/resources/resource-1?playSessionId=session-1.proof\n' +
        '/emby/Playback/session-1/resources/resource-2?playSessionId=session-1.proof\n'
    );
  });

  it('has no default protocol base', () => {
    for (const base of [undefined, '', '/']) {
      expect(() => rewritePlaybackManifest(manifest, base)).toThrow(/protocol base/);
    }
  });

  it('refuses a base made only of slashes or with a doubled slash instead of collapsing it', () => {
    for (const base of ['//', '///', '//jellyfin', '/deovr//', '/a//b']) {
      expect(() => rewritePlaybackManifest(manifest, base), base).toThrow(/protocol base/);
    }
    expect(rewritePlaybackManifest(manifest, '/deovr/')).toContain('/deovr/Playback/');
  });
});
