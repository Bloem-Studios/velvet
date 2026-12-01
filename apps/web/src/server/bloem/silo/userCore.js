import { deviceCredentialHeaders } from '../../core-device-credentials.js';
import { CoreUnavailableError } from './core.js';

// Bloem: Core calls made *as* a Silo app's signed-in user. Core gives per-user data (resume, favorites, history,
// continue watching, client policy, playback ownership) only to that user's principal. A Silo app signs in with a
// Velvet device credential (an app password: username + code), and the protocol service token plus the
// credential headers make Core resolve the call as a `user_device` principal that "reads the catalog, plays and
// keeps its owner's user data" (Core authorization.go; docs/bloem/silo-client-velvet-notes.md).
//
// `createUserCoreClient({ baseUrl, protocolServiceToken })` → `forCredential({ username, code }, { source })` →
// `{ request, json, send }`:
// - `request(method, path, { query, body, headers, accept, timeoutMs })` → the fetch Response (caller reads or
//   discards it; streaming answers keep their body);
// - `json(method, path, options)` → `{ status, body, headers }` for any status (body null when not JSON);
// - `send(method, path, options)` → the parsed 2xx JSON body, else throws CoreRequestError (status, code).
// Network failures and timeouts throw CoreUnavailableError (map to 503).

export const USER_CORE_TIMEOUT_MS = 15_000;

export class CoreRequestError extends Error {
  constructor(operation, status, code) {
    super(`Core ${operation} answered ${status}${code ? ` (${code})` : ''}`);
    this.name = 'CoreRequestError';
    this.status = status;
    this.code = code || '';
  }
}

const queryString = (query) => {
  if (!query) return '';
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === '') continue;
    for (const item of Array.isArray(value) ? value : [value]) {
      if (item !== undefined && item !== null && item !== '') params.append(key, String(item));
    }
  }
  const text = params.toString();
  return text ? `?${text}` : '';
};

export function createUserCoreClient({ baseUrl, protocolServiceToken, fetchImpl = fetch } = {}) {
  const origin = typeof baseUrl === 'string' ? baseUrl.trim().replace(/\/+$/, '') : '';
  const token = typeof protocolServiceToken === 'string' ? protocolServiceToken.trim() : '';
  const configured = Boolean(origin && token);

  function forCredential(credential, { source } = {}) {
    const identityHeaders = deviceCredentialHeaders(credential, { protocol: 'jellyfin', source });

    async function request(method, path, { query, body, headers = {}, accept, timeoutMs } = {}) {
      if (!configured) throw new CoreUnavailableError(`${method} ${path}`, { reason: 'not_configured' });
      const signal = AbortSignal.timeout(timeoutMs ?? USER_CORE_TIMEOUT_MS);
      const init = {
        method,
        headers: {
          Authorization: `Bearer ${token}`,
          'Velvet-API-Version': 'v1',
          Accept: accept ?? 'application/json',
          ...identityHeaders,
          ...headers,
        },
        redirect: 'error',
        signal,
      };
      if (body !== undefined) {
        init.body = JSON.stringify(body);
        init.headers['Content-Type'] = 'application/json';
      }
      try {
        return await fetchImpl(`${origin}${path}${queryString(query)}`, init);
      } catch {
        throw new CoreUnavailableError(`${method} ${path}`, {
          reason: signal.aborted ? 'timeout' : 'unreachable',
        });
      }
    }

    async function json(method, path, options) {
      const response = await request(method, path, options);
      let parsed = null;
      const type = response.headers.get('content-type') || '';
      if (/json/i.test(type)) {
        try {
          parsed = await response.json();
        } catch {
          parsed = null;
        }
      } else {
        await response.body?.cancel().catch(() => {});
      }
      return { status: response.status, body: parsed, headers: response.headers };
    }

    async function send(method, path, options) {
      const answer = await json(method, path, options);
      if (answer.status >= 200 && answer.status < 300) return answer.body;
      if (answer.status >= 500) {
        throw new CoreUnavailableError(`${method} ${path}`, { status: answer.status });
      }
      const code = answer.body?.error?.code || answer.body?.code || '';
      throw new CoreRequestError(`${method} ${path}`, answer.status, code);
    }

    return { request, json, send };
  }

  return { configured, forCredential };
}
