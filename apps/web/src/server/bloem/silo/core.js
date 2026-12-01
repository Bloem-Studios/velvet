// Bloem: the Silo façade's client for Velvet Core's play log (Phase 3,
// apps/server/internal/httpapi/bloem_activity_routes.go) and scene covers (artwork.go, images.go).
// Every call carries the gateway's own service token (VELVET_SERVER_GATEWAY_TOKEN, a device token
// with server:admin), Velvet's API version and a timeout, and refuses redirects. The token stays in
// the request header: it is never in a result, an error or a log line. Anything but the answers
// mapped here is a CoreUnavailableError, which the façade answers with 503
// {"error":"service_unavailable"}.

export const CORE_TIMEOUT_MS = 10_000;

const LIVE_PATH = '/api/v1/bloem/admin/activity/live';
const HISTORY_PATH = '/api/v1/bloem/admin/activity/history';

// Core answers a cover's metadata with the asset's own content route (artwork.go
// generatedAssetContentURL). Only that exact shape is followed with the service token.
const CONTENT_PATH =
  /^\/api\/v1\/libraries\/[A-Za-z0-9_-]{1,128}\/generated-assets\/[A-Za-z0-9_-]{1,128}\/content$/;
/** Image types a cover is passed on as; anything else (SVG, HTML, …) is refused. */
export const COVER_TYPES = Object.freeze([
  'image/jpeg',
  'image/png',
  'image/webp',
  'image/avif',
  'image/gif',
]);
// Bloem: the artwork getArtwork reads (Core ArtworkTargetKind / ArtworkRole), for the Silo client cards.
const ARTWORK_KINDS = new Set(['scene', 'performer', 'studio']);
const ARTWORK_ROLES = new Set(['cover', 'backdrop', 'portrait', 'logo', 'mark']);
/** The largest cover the façade passes on, in bytes. */
export const COVER_MAX_BYTES = 10 * 1024 * 1024;

/** Core could not answer as expected. Carries only a reason and an HTTP status, never a body. */
export class CoreUnavailableError extends Error {
  constructor(operation, { status, reason } = {}) {
    super(
      `Velvet Core ${operation} failed${status ? ` (${status})` : reason ? ` (${reason})` : ''}`
    );
    this.name = 'CoreUnavailableError';
    this.operation = operation;
    if (status) this.status = status;
    if (reason) this.reason = reason;
  }
}

const isNonEmptyString = (value) => typeof value === 'string' && value.trim() !== '';

const discard = (response) => response.body?.cancel().catch(() => {});

/**
 * `createCoreClient({ baseUrl, serviceToken, fetchImpl })`: listLive, listHistory, getCover, getArtwork and
 * stopSession. Without a base URL or token every call rejects with CoreUnavailableError.
 */
export function createCoreClient({
  baseUrl,
  serviceToken,
  fetchImpl = fetch,
  timeoutMs = CORE_TIMEOUT_MS,
} = {}) {
  const configured = isNonEmptyString(baseUrl) && isNonEmptyString(serviceToken);
  const origin = configured ? baseUrl.trim().replace(/\/+$/, '') : '';
  const token = configured ? serviceToken.trim() : '';

  /** One Core request; resolves with the Response, which the caller reads or discards. */
  async function call(operation, method, path, accept = 'application/json') {
    if (!configured) throw new CoreUnavailableError(operation, { reason: 'not_configured' });
    const signal = AbortSignal.timeout(timeoutMs);
    try {
      return await fetchImpl(`${origin}${path}`, {
        method,
        headers: {
          Authorization: `Bearer ${token}`,
          'Velvet-API-Version': 'v1',
          Accept: accept,
        },
        redirect: 'error',
        signal,
      });
    } catch {
      throw new CoreUnavailableError(operation, {
        reason: signal.aborted ? 'timeout' : 'unreachable',
      });
    }
  }

  /** The JSON object of a 2xx answer; anything else is CoreUnavailableError. */
  async function readObject(operation, response) {
    if (!response.ok) {
      await discard(response);
      throw new CoreUnavailableError(operation, { status: response.status });
    }
    try {
      const body = await response.json();
      if (body && typeof body === 'object' && !Array.isArray(body)) return body;
    } catch {
      // Falls through to bad_body.
    }
    throw new CoreUnavailableError(operation, { reason: 'bad_body' });
  }

  /** A 2xx JSON object with an `items` array (Core's list answers). */
  async function readJson(operation, response) {
    const body = await readObject(operation, response);
    if (Array.isArray(body.items)) return body;
    throw new CoreUnavailableError(operation, { reason: 'bad_body' });
  }

  /** Core's error code from a JSON error body (`{"error":{"code":…}}`), or null. */
  async function errorCode(response) {
    try {
      const body = await response.json();
      return typeof body?.error?.code === 'string' ? body.error.code : null;
    } catch {
      return null;
    }
  }

  const client = {
    /** Now Playing: Core's LiveSession rows (camelCase), at most 200. */
    async listLive() {
      const body = await readJson('list live', await call('list live', 'GET', LIVE_PATH));
      return body.items;
    },

    /**
     * Play History, one page: `{items, nextCursor}` (nextCursor null on the last page). Takes
     * Core's own parameter names; empty ones are left out.
     */
    async listHistory({ accountDigest, completed, limit, cursor } = {}) {
      const query = new URLSearchParams();
      if (isNonEmptyString(accountDigest)) query.set('accountDigest', accountDigest);
      if (typeof completed === 'boolean') query.set('completed', String(completed));
      if (Number.isSafeInteger(limit)) query.set('limit', String(limit));
      if (isNonEmptyString(cursor)) query.set('cursor', cursor);
      const search = query.size > 0 ? `?${query}` : '';
      const body = await readJson(
        'list history',
        await call('list history', 'GET', `${HISTORY_PATH}${search}`)
      );
      return {
        items: body.items,
        nextCursor: isNonEmptyString(body.nextCursor) ? body.nextCursor : null,
      };
    },

    /**
     * A scene's cover: `{body, contentType, contentLength}` with the image's byte stream (the
     * caller reads or cancels it), or null when the scene has no ready cover (Core 404, or no
     * asset URL yet). Reads the cover's metadata, then the asset content it names, both with the
     * service token. Content that is not one of COVER_TYPES, or announces more than
     * COVER_MAX_BYTES, is CoreUnavailableError.
     */
    async getCover({ libraryId, sceneId } = {}) {
      return client.getArtwork({
        libraryId,
        targetKind: 'scene',
        targetId: sceneId,
        role: 'cover',
      });
    },

    /**
     * Bloem: any catalog artwork the Silo client cards show (a scene's cover or backdrop, a
     * performer's portrait, a studio's logo or mark), exactly as getCover: `{body, contentType,
     * contentLength}` or null when there is none.
     */
    async getArtwork({ libraryId, targetKind, targetId, role } = {}) {
      if (
        !isNonEmptyString(libraryId) ||
        !isNonEmptyString(targetId) ||
        !ARTWORK_KINDS.has(targetKind) ||
        !ARTWORK_ROLES.has(role)
      ) {
        return null;
      }
      const operation = role === 'cover' && targetKind === 'scene' ? 'get cover' : 'get artwork';
      const metadataPath =
        `/api/v1/libraries/${encodeURIComponent(libraryId)}/artwork/${targetKind}/` +
        `${encodeURIComponent(targetId)}/${role}`;
      const metadata = await call(operation, 'GET', metadataPath);
      if (metadata.status === 404) {
        await discard(metadata);
        return null;
      }
      const artwork = await readObject(operation, metadata);
      if (artwork.url === '' || artwork.url === undefined || artwork.url === null) return null;
      if (typeof artwork.url !== 'string' || !CONTENT_PATH.test(artwork.url)) {
        throw new CoreUnavailableError(operation, { reason: 'bad_body' });
      }

      const content = await call(operation, 'GET', artwork.url, COVER_TYPES.join(', '));
      if (content.status === 404) {
        await discard(content);
        return null;
      }
      if (!content.ok || !content.body) {
        await discard(content);
        throw new CoreUnavailableError(operation, { status: content.status });
      }
      const contentType = (content.headers.get('content-type') ?? '')
        .split(';', 1)[0]
        .trim()
        .toLowerCase();
      const lengthHeader = content.headers.get('content-length');
      const contentLength =
        lengthHeader !== null && /^\d{1,15}$/.test(lengthHeader.trim())
          ? Number(lengthHeader.trim())
          : null;
      if (!COVER_TYPES.includes(contentType)) {
        await discard(content);
        throw new CoreUnavailableError(operation, { reason: 'not_an_image' });
      }
      if (contentLength !== null && contentLength > COVER_MAX_BYTES) {
        await discard(content);
        throw new CoreUnavailableError(operation, { reason: 'too_large' });
      }
      return { body: content.body, contentType, contentLength };
    },

    /**
     * Stops a live session (Core revokes it for its viewer): 'stopped', or 'not_found' when Core
     * answers 404 playback_not_found. Any other 404 (a Core without the play log) is an outage.
     */
    async stopSession(sessionId) {
      const response = await call(
        'stop session',
        'DELETE',
        `${LIVE_PATH}/${encodeURIComponent(String(sessionId))}`
      );
      if (response.status === 204 || response.ok) {
        await discard(response);
        return 'stopped';
      }
      if (response.status === 404 && (await errorCode(response)) === 'playback_not_found') {
        return 'not_found';
      }
      await discard(response);
      throw new CoreUnavailableError('stop session', { status: response.status });
    },
  };
  return client;
}
