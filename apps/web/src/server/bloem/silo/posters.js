import { Readable, Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';

import { sendError } from './authRoutes.js';
import { COVER_MAX_BYTES } from './core.js';
import { signImage, signPoster, verifyImage, verifyPoster } from './crypto.js';

// Bloem: the poster images on the apps' session cards. A card's poster_url is a signed façade
// link, `/api/bloem/silo/poster/<payload>.<sig>` (payload = base64url("sceneId|libraryId|exp"),
// sig = base64url(HMAC-SHA256(BLOEM_SILO_POSTER_KEY, payload))), because the apps load images
// without Authorization. The route checks the signature and expiry, reads the scene's cover from
// Velvet Core with the gateway's service token (core.getCover) and streams it.
//
// A bad, expired or unknown link and a scene without a cover are the same bare 404 (the app shows
// its placeholder). Core failing is 503. Only the image's type and length are passed on.

export const POSTER_PATH = '/api/bloem/silo/poster/';
/** A poster link stays good for at least this long… */
export const POSTER_TTL_SECONDS = 3600;
/** …and its expiry is rounded up to this step, so a card's link (and the apps' image cache key)
 * stays the same across polls for up to ten minutes. */
export const POSTER_EXPIRY_STEP_SECONDS = 600;
/** Longer tokens are not ours (two UUIDs, an expiry and a signature are ~150 characters). */
const TOKEN_MAX = 512;

/** The signed façade poster path for a scene, good for at least an hour. */
export function createPosterUrl({ posterKey, now = Date.now }) {
  return ({ sceneId, libraryId }) => {
    const earliest = Math.floor(now() / 1000) + POSTER_TTL_SECONDS;
    const exp = Math.ceil(earliest / POSTER_EXPIRY_STEP_SECONDS) * POSTER_EXPIRY_STEP_SECONDS;
    return `${POSTER_PATH}${signPoster({ sceneId, libraryId, exp }, posterKey)}`;
  };
}

/** Passes bytes through until more than `max` have gone by, then fails the stream. */
const byteLimit = (max) => {
  let seen = 0;
  const limit = new Transform({
    transform(chunk, encoding, callback) {
      seen += chunk.length;
      if (seen <= max) return callback(null, chunk);
      limit.exceeded = true;
      return callback(new Error('cover larger than the limit'));
    },
  });
  limit.exceeded = false;
  return limit;
};

const notFound = (res) => {
  res.set('Cache-Control', 'no-store');
  return sendError(res, 404, 'not_found');
};

/**
 * Streams an image Core handed over (`{body, contentType, contentLength}`): only its type and
 * length are passed on. A failure while streaming breaks the connection, so the app never shows
 * half an image; an image over COVER_MAX_BYTES is logged.
 */
async function sendImage(req, res, cover, logger) {
  res.status(200);
  res.set({
    'Content-Type': cover.contentType,
    'Cache-Control': 'private, max-age=3600',
    'X-Content-Type-Options': 'nosniff',
  });
  if (cover.contentLength !== null) res.set('Content-Length', String(cover.contentLength));
  if (req.method === 'HEAD') {
    await cover.body.cancel().catch(() => {});
    return res.end();
  }
  const limit = byteLimit(COVER_MAX_BYTES);
  try {
    await pipeline(Readable.fromWeb(cover.body), limit, res);
  } catch {
    // The status line is out: pipeline has destroyed the response (cutting the connection
    // rather than ending a short or oversized image) and released Core's body. A viewer
    // leaving early is not worth a line; a cover over the limit is.
    if (limit.exceeded) {
      try {
        logger?.error?.('Silo façade: Velvet Core cover over the size limit', {
          operation: 'get cover',
          reason: 'too_large',
        });
      } catch {
        // Logging never changes an answer.
      }
    }
  }
  return undefined;
}

/**
 * Registers GET /api/bloem/silo/poster/:token (no Authorization) on the façade router, before
 * its catch-all. Core failures before the first byte go to the router's error handler (503);
 * a failure while streaming breaks the connection, so the app never shows half an image.
 */
export function registerPosterRoute(router, { core, rateLimiter, posterKey, now, logger }) {
  // Poster tokens are base64url, so a percent-escape is never ours; answering here keeps a
  // malformed one (which Express would fail to decode into :token, a 400) a bare 404.
  router.use(POSTER_PATH, (req, res, next) => (req.url.includes('%') ? notFound(res) : next()));
  router.get(`${POSTER_PATH}:token`, rateLimiter, async (req, res, next) => {
    const { token } = req.params;
    const poster =
      typeof token === 'string' && token.length <= TOKEN_MAX
        ? verifyPoster(token, posterKey, Math.floor(now() / 1000))
        : null;
    if (!poster) return notFound(res);

    let cover;
    try {
      cover = await core.getCover(poster);
    } catch (error) {
      res.set('Cache-Control', 'no-store');
      return next(error);
    }
    if (!cover) return notFound(res);

    return sendImage(req, res, cover, logger);
  });
}

// Bloem: the Silo client apps' card artwork (catalog.js): a scene's cover or backdrop, a performer's portrait, a
// studio's logo or mark, at `/api/bloem/silo/image/<payload>.<sig>` (crypto.js signImage), root-relative, fetched
// anonymously by the apps. Same key, lifetime and ten-minute rounding as the posters, so a card's URL (and the
// apps' image cache key) is stable across reads. A scene backdrop falls back to the scene's cover (Velvet scenes
// rarely have an uploaded backdrop; the 16:9 cover is one).
export const IMAGE_PATH = '/api/bloem/silo/image/';

/** `({kind, targetId, libraryId, role}) => signed path`, good for at least an hour. */
export function createImageUrl({ posterKey, now = Date.now }) {
  return ({ kind, targetId, libraryId, role }) => {
    const earliest = Math.floor(now() / 1000) + POSTER_TTL_SECONDS;
    const exp = Math.ceil(earliest / POSTER_EXPIRY_STEP_SECONDS) * POSTER_EXPIRY_STEP_SECONDS;
    return `${IMAGE_PATH}${signImage({ kind, targetId, libraryId, role, exp }, posterKey)}`;
  };
}

/** Registers GET (and HEAD) /api/bloem/silo/image/:token (no Authorization), before the catch-all. */
export function registerImageRoute(router, { core, rateLimiter, posterKey, now, logger }) {
  router.use(IMAGE_PATH, (req, res, next) => (req.url.includes('%') ? notFound(res) : next()));
  router.get(`${IMAGE_PATH}:token`, rateLimiter, async (req, res, next) => {
    const { token } = req.params;
    const image =
      typeof token === 'string' && token.length <= TOKEN_MAX
        ? verifyImage(token, posterKey, Math.floor(now() / 1000))
        : null;
    if (!image) return notFound(res);

    let artwork;
    try {
      const target = {
        libraryId: image.libraryId,
        targetKind: image.kind,
        targetId: image.targetId,
      };
      artwork = await core.getArtwork({ ...target, role: image.role });
      if (!artwork && image.kind === 'scene' && image.role === 'backdrop') {
        artwork = await core.getArtwork({ ...target, role: 'cover' });
      }
    } catch (error) {
      res.set('Cache-Control', 'no-store');
      return next(error);
    }
    if (!artwork) return notFound(res);
    return sendImage(req, res, artwork, logger);
  });
}
