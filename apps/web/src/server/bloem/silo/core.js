// Bloem: the Silo façade's client for Velvet Core's play log (Phase 3,
// apps/server/internal/httpapi/bloem_activity_routes.go). Every call carries the gateway's own
// service token (VELVET_SERVER_GATEWAY_TOKEN, a device token with server:admin), Velvet's API
// version and a timeout. The token stays in the request header: it is never in a result, an error
// or a log line. Anything but the answers mapped here is a CoreUnavailableError, which the façade
// answers with 503 {"error":"service_unavailable"}.

export const CORE_TIMEOUT_MS = 10_000;

const LIVE_PATH = '/api/v1/bloem/admin/activity/live';
const HISTORY_PATH = '/api/v1/bloem/admin/activity/history';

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
 * `createCoreClient({ baseUrl, serviceToken, fetchImpl })`: listLive, listHistory and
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
  async function call(operation, method, path) {
    if (!configured) throw new CoreUnavailableError(operation, { reason: 'not_configured' });
    const signal = AbortSignal.timeout(timeoutMs);
    try {
      return await fetchImpl(`${origin}${path}`, {
        method,
        headers: {
          Authorization: `Bearer ${token}`,
          'Velvet-API-Version': 'v1',
          Accept: 'application/json',
        },
        signal,
      });
    } catch {
      throw new CoreUnavailableError(operation, {
        reason: signal.aborted ? 'timeout' : 'unreachable',
      });
    }
  }

  /** The JSON object of a 2xx answer; anything else is CoreUnavailableError. */
  async function readJson(operation, response) {
    if (!response.ok) {
      await discard(response);
      throw new CoreUnavailableError(operation, { status: response.status });
    }
    let body;
    try {
      body = await response.json();
    } catch {
      throw new CoreUnavailableError(operation, { reason: 'bad_body' });
    }
    if (!body || typeof body !== 'object' || !Array.isArray(body.items)) {
      throw new CoreUnavailableError(operation, { reason: 'bad_body' });
    }
    return body;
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

  return {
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
}
