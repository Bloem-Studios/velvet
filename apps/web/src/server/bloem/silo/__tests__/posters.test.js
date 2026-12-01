// @vitest-environment node
import crypto from 'node:crypto';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { COVER_MAX_BYTES } from '../core.js';
import { signPoster, verifyPoster } from '../crypto.js';
import { createPosterUrl } from '../posters.js';
import {
  LIVE_FIXTURE,
  POSTER_KEY,
  SECRET_VALUES,
  SERVICE_TOKEN,
  closeServers,
  coverBytes,
  logged,
  posterToken,
  startFacade,
} from './helpers/facade.js';

// The poster route: GET /api/bloem/silo/poster/<base64url(sceneId|libraryId|exp)>.<hmac>, no
// Authorization (the apps' image loaders send none). The façade checks the HMAC and expiry, reads
// the scene's cover from Velvet Core with the gateway's service token (artwork metadata
// GET /api/v1/libraries/{lib}/artwork/scene/{scene}/cover → {status, url}; then the url, the
// generated asset's /content), and passes on only the image bytes, type and length.

afterEach(closeServers);

const [LIVE] = LIVE_FIXTURE.items;
const SCENE = LIVE.sceneId;
const LIBRARY = LIVE.libraryId;
const COVER = coverBytes(7, 4096);
const POSTER = '/api/bloem/silo/poster/';
const ARTWORK_PATH = `/api/v1/libraries/${LIBRARY}/artwork/scene/${SCENE}/cover`;
const CONTENT_PATH = new RegExp(`^/api/v1/libraries/${LIBRARY}/generated-assets/[^/]+/content$`);

const withCover = (cover = { bytes: COVER, contentType: 'image/png' }) => ({
  fake: { covers: { [SCENE]: cover } },
});

/** A poster path for the scene, signed now with the façade's key. */
const posterFor = (ctx, ids = { sceneId: SCENE, libraryId: LIBRARY }) =>
  createPosterUrl({ posterKey: POSTER_KEY, now: ctx.clock.now })(ids);

function expectBare404(res, label) {
  expect(res.status, label).toBe(404);
  expect(res.json, label).toMatchObject({ error: 'not_found' });
  expect(res.headers['cache-control'], label).toBe('no-store');
}

describe('Silo façade: signed posters', () => {
  it('test_poster_valid_streams_cover', async () => {
    const ctx = await startFacade(withCover());
    const res = await ctx.request('GET', posterFor(ctx));
    expect(res.status).toBe(200);
    expect(res.raw.equals(COVER)).toBe(true);
    expect(res.headers['content-type']).toBe('image/png');
    expect(res.headers['content-length']).toBe(String(COVER.length));
    expect(res.headers['cache-control']).toBe('private, max-age=3600');
    expect(res.headers['x-content-type-options']).toBe('nosniff');
    // Nothing else of Core's answer is passed on.
    for (const header of ['etag', 'set-cookie', 'content-disposition', 'x-core-internal']) {
      expect(res.headers[header], header).toBeUndefined();
    }

    // Two Core reads, both with the gateway's service token: the metadata, then its asset url.
    const [metadata, content] = ctx.core.state.calls;
    expect(ctx.core.state.calls).toHaveLength(2);
    expect(metadata).toMatchObject({ method: 'GET', path: ARTWORK_PATH });
    expect(content.method).toBe('GET');
    expect(content.path).toMatch(CONTENT_PATH);
    for (const call of [metadata, content]) {
      expect(new Headers(call.headers).get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);
    }
    // Rate limited like every façade route.
    expect(ctx.limited.some((entry) => entry.startsWith(`GET ${POSTER}`))).toBe(true);

    // HEAD: the same headers, no body.
    const head = await ctx.request('HEAD', posterFor(ctx));
    expect(head.status).toBe(200);
    expect(head.headers['content-type']).toBe('image/png');
    expect(head.headers['content-length']).toBe(String(COVER.length));
    expect(head.raw.length).toBe(0);

    // JPEG and WebP covers keep their type; a charset or other parameter is dropped.
    for (const contentType of ['image/jpeg', 'image/webp; q=1']) {
      const other = await startFacade(withCover({ bytes: COVER, contentType }));
      const answer = await other.request('GET', posterFor(other));
      expect(answer.status, contentType).toBe(200);
      expect(answer.headers['content-type']).toBe(contentType.split(';')[0]);
    }

    // A cover larger than a few chunks still arrives whole.
    const big = coverBytes(9, 3 * 1024 * 1024);
    const large = await startFacade(withCover({ bytes: big, contentType: 'image/png' }));
    const whole = await large.request('GET', posterFor(large));
    expect(whole.status).toBe(200);
    expect(whole.raw.equals(big)).toBe(true);
  });

  it('test_poster_bad_or_expired_404', async () => {
    const ctx = await startFacade(withCover());
    const good = posterToken(posterFor(ctx));
    const [payload, sig] = good.split('.');
    const otherKey = crypto.randomBytes(32).toString('base64');
    const exp = Math.floor(ctx.clock.now() / 1000) + 3600;
    const flip = (text) => (text[0] === 'A' ? 'B' : 'A') + text.slice(1);
    const forged = Buffer.from(`${SCENE}|${LIBRARY}|${exp + 86_400}`).toString('base64url');

    for (const [label, token] of [
      ['another key', signPoster({ sceneId: SCENE, libraryId: LIBRARY, exp }, otherKey)],
      ['tampered signature', `${payload}.${flip(sig)}`],
      ['tampered payload', `${flip(payload)}.${sig}`],
      ['longer expiry, old signature', `${forged}.${sig}`],
      ['no signature', payload],
      ['empty signature', `${payload}.`],
      ['three parts', `${good}.x`],
      ['garbage', 'not-a-token'],
      ['too long', `${'A'.repeat(600)}.${sig}`],
    ]) {
      expectBare404(await ctx.request('GET', `${POSTER}${encodeURIComponent(token)}`), label);
    }
    // A malformed percent-escape (Express cannot decode it into :token) is the same bare 404.
    expectBare404(await ctx.request('GET', `${POSTER}%E0%A4%A`), 'malformed escape');
    expectBare404(await ctx.request('GET', `${POSTER}${payload}%2E${sig}`), 'escaped dot');
    // Core is never asked for a token the façade did not sign.
    expect(ctx.core.state.calls).toEqual([]);

    // Expired: good until exp, then 404, Core not asked.
    const fresh = posterFor(ctx);
    const expiry = Number(
      Buffer.from(posterToken(fresh).split('.')[0], 'base64url').toString().split('|')[2]
    );
    ctx.clock.advance(expiry - Math.floor(ctx.clock.now() / 1000) - 1);
    expect((await ctx.request('GET', fresh)).status).toBe(200);
    const calls = ctx.core.state.calls.length;
    ctx.clock.advance(1);
    expectBare404(await ctx.request('GET', fresh), 'expired');
    expect(ctx.core.state.calls).toHaveLength(calls);

    // A genuine token for a scene with no cover: Core's 404 (no artwork row), a cover that is not
    // ready yet (no url), and an asset whose content is gone are all a bare 404.
    for (const [label, setup] of [
      ['no artwork', { fake: { covers: {} } }],
      ['pending', withCover('pending')],
    ]) {
      const none = await startFacade(setup);
      expectBare404(await none.request('GET', posterFor(none)), label);
    }
    const gone = await startFacade(withCover());
    gone.core.state.contentFailure = 404;
    expectBare404(await gone.request('GET', posterFor(gone)), 'content gone');

    // Paths around the route stay the façade's 404.
    for (const path of [POSTER, `${POSTER}a/b`, '/api/bloem/silo/poster']) {
      const res = await ctx.request('GET', path);
      expect(res.status, path).toBe(404);
      expect(res.json, path).toMatchObject({ error: 'not_found' });
    }
  });

  it('answers 503 when Core fails or sends something other than a cover image', async () => {
    const ctx = await startFacade({ ...withCover(), coreOptions: { timeoutMs: 50 } });
    for (const failure of ['throw', 'hang', 500, 503, 401, 403, 'html']) {
      ctx.core.state.failure = failure;
      const res = await ctx.request('GET', posterFor(ctx));
      expect(res.status, `metadata ${failure}`).toBe(503);
      expect(res.json).toEqual({ error: 'service_unavailable' });
      expect(res.headers['cache-control']).toBe('no-store');
      expect(res.text).not.toContain(SERVICE_TOKEN);
    }
    ctx.core.state.failure = null;
    for (const failure of ['throw', 500, 401, 'html']) {
      ctx.core.state.contentFailure = failure;
      const res = await ctx.request('GET', posterFor(ctx));
      expect(res.status, `content ${failure}`).toBe(503);
    }

    // Only raster image types; SVG (scriptable) and anything else are refused.
    for (const contentType of ['image/svg+xml', 'text/html', 'application/octet-stream', '']) {
      const odd = await startFacade(withCover({ bytes: COVER, contentType }));
      const res = await odd.request('GET', posterFor(odd));
      expect(res.status, contentType).toBe(503);
      expect(res.json).toEqual({ error: 'service_unavailable' });
    }

    // A cover announced larger than the cap is refused before any byte is sent.
    const huge = await startFacade(
      withCover({ bytes: COVER, contentType: 'image/png', contentLength: COVER_MAX_BYTES + 1 })
    );
    expect((await huge.request('GET', posterFor(huge))).status).toBe(503);

    // A metadata url that is not Core's own asset content route is never fetched.
    const elsewhere = await startFacade(withCover());
    const realFetch = elsewhere.core.fetchImpl.getMockImplementation();
    elsewhere.core.fetchImpl.mockImplementation(async (url, init) => {
      if (String(url).endsWith('/cover')) {
        return Response.json({ status: 'ready', url: 'http://attacker.test/steal' });
      }
      return realFetch(url, init);
    });
    expect((await elsewhere.request('GET', posterFor(elsewhere))).status).toBe(503);
    expect(elsewhere.core.fetchImpl.mock.calls.map(([url]) => String(url))).toEqual([
      expect.stringMatching(/\/cover$/),
    ]);

    expect(ctx.logger.error).toHaveBeenCalled();
    for (const value of SECRET_VALUES) expect(logged(ctx.logger)).not.toContain(value);
  });

  it('cuts off a cover that grows past the cap while streaming', async () => {
    const ctx = await startFacade(withCover());
    const realFetch = ctx.core.fetchImpl.getMockImplementation();
    ctx.core.fetchImpl.mockImplementation(async (url, init) => {
      if (!String(url).endsWith('/content')) return realFetch(url, init);
      // No Content-Length: the size is only known as the bytes arrive.
      const chunk = Buffer.alloc(1024 * 1024, 1);
      let sent = 0;
      const body = new ReadableStream({
        pull(controller) {
          if (sent > COVER_MAX_BYTES) return controller.close();
          sent += chunk.length;
          controller.enqueue(new Uint8Array(chunk));
        },
      });
      return new Response(body, { status: 200, headers: { 'content-type': 'image/jpeg' } });
    });
    // The status line is already out, so the façade breaks the connection instead of ending the
    // body: the app sees a failed image, never a truncated one.
    const outcome = await ctx.request('GET', posterFor(ctx)).then(
      (res) => (res.complete ? `complete ${res.raw.length}` : 'cut'),
      () => 'cut'
    );
    expect(outcome).toBe('cut');
    // It was the size limit that cut it, and the line says so without the token.
    await vi.waitFor(() => expect(logged(ctx.logger)).toContain('too_large'));
    expect(logged(ctx.logger)).not.toContain(SERVICE_TOKEN);
  });

  it('test_session_poster_url_is_signed_and_resolves', async () => {
    const ctx = await startFacade(withCover());
    // The admin lists sessions (Task 3's mapping) and the app loads a card's poster_url as given,
    // relative to the server, without Authorization.
    const sessions = await ctx.as('GET', '/api/v2/admin/sessions');
    expect(sessions.status).toBe(200);
    const card = sessions.json.items.find((row) => row.session_id === LIVE.sessionId);
    expect(card.poster_url).toMatch(/^\/api\/bloem\/silo\/poster\/[\w-]+\.[\w-]+$/);
    const nowSeconds = Math.floor(ctx.clock.now() / 1000);
    expect(verifyPoster(posterToken(card.poster_url), POSTER_KEY, nowSeconds)).toEqual({
      sceneId: SCENE,
      libraryId: LIBRARY,
    });

    const image = await ctx.request('GET', card.poster_url);
    expect(image.status).toBe(200);
    expect(image.raw.equals(COVER)).toBe(true);
    expect(image.headers['content-type']).toBe('image/png');
    expect(image.headers['cache-control']).toBe('private, max-age=3600');

    // A card whose scene has no cover gets a poster_url that answers 404 (the app's placeholder).
    const other = sessions.json.items.find((row) => row.session_id === 'ps-direct-2');
    expectBare404(await ctx.request('GET', other.poster_url), 'no cover');

    // After its lifetime the same link is dead; the next listing signs a new one (the façade's
    // access token has expired by then too, so the signer is asked directly).
    ctx.clock.advance(4200);
    expectBare404(await ctx.request('GET', card.poster_url), 'expired');
    const renewed = posterFor(ctx);
    expect(renewed).not.toBe(card.poster_url);
    expect((await ctx.request('GET', renewed)).status).toBe(200);
  });
});
