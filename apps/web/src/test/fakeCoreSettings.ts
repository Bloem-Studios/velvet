// A fake Velvet Core behind `fetch` for settings tests that drive the real client path: the
// session lookup (/auth/user), system info, the whole-document settings resource and the
// revisioned account-sync resource. Each request is answered for the account whose session
// cookie the browser held when the request arrived, as Core does.
//
// Core enforces clear generations as the real one does: GET /api/v1/user-data
// answers each account's generations, every user-data answer carries Velvet-Clear-Generations,
// a settings write or an account-sync apply without its category's clearGeneration answers 428
// (malformed: 400) before expectedAccount is checked, and one made against another generation
// answers 409 user_data_erased and writes nothing. `clear(userId, categories)` is a clear made on
// another device: it deletes those categories' documents and bumps their generations. Each such
// answer also names the account it was made for (Velvet-Account, its account pin).
//
// `hold(match)` stops the first matching request until `release()`. A held write is applied
// when released, as if it reached Core late; with `{ snapshot: true }` a held read answers
// what Core held when it arrived. A held request rejects as aborted when its signal aborts.
// `idle()` waits until no request is in flight and the page has nothing queued that could send
// one (pendingWork), so a test can end without leaking requests into the next one.

import { createHash } from 'node:crypto';
import { addPendingWork, settled } from './pendingWork';

export interface FakeUser {
  id: string;
  email: string;
  name: string;
  sub: string;
  /** The issuer the session recorded (the gateway's discovery issuer). */
  issuer: string;
  /** The `iss` of the access token Core verifies, when it differs from the session's issuer. */
  tokenIssuer?: string;
}

export const fakeUser = (id: string): FakeUser => ({
  id,
  email: `${id}@example.test`,
  name: id,
  sub: id,
  issuer: 'issuer',
});

/** The account subject the web client keys a fake user's browser data by. */
export const fakeSubject = (user: FakeUser): string => `oidc\0${user.issuer}\0${user.sub}`;

/** The account Core names a fake user's session by, from its access token's claims; the
 * gateway serves it on /auth/user as `accountPin`. */
export const fakeAccountPin = (user: FakeUser): string =>
  createHash('sha256')
    .update(`oidc\0${user.tokenIssuer ?? user.issuer}\0${user.sub}`, 'utf8')
    .digest('hex');

export const CLEAR_CATEGORIES = [
  'resume',
  'scene_favorites',
  'entity_favorites.performers',
  'entity_favorites.studios',
  'entity_favorites.tags',
  'playlists',
  'history',
  'settings',
  'recommendation_feedback',
  'release_following',
] as const;
export type ClearCategory = (typeof CLEAR_CATEGORIES)[number];

export interface CoreRequest {
  method: string;
  path: string;
  query: URLSearchParams;
  /** The session the request was answered for. */
  principal?: FakeUser | null;
  body: any;
  account: string | null;
  signal: AbortSignal;
  aborted: boolean;
  status?: number;
  /** False when the request named another account than the session's. */
  accountMatches?: boolean;
}

export interface HeldRequest {
  /** Resolves with the request once it arrives. */
  arrived: Promise<CoreRequest>;
  /** Answers the request; `after` runs as soon as the answer is delivered, before the
   * client handles it. */
  release: (after?: () => void) => void;
  readonly request: CoreRequest | undefined;
}

interface Hold {
  matches: (request: CoreRequest) => boolean;
  snapshot: boolean;
  claimed: boolean;
  released: boolean;
  request?: CoreRequest;
  arrive: (request: CoreRequest) => void;
  resume?: () => void;
  after?: () => void;
}

interface StoredDocument {
  value: Record<string, unknown>;
  updatedAt: string;
}

const SETTINGS_PATH = /^\/api\/v1\/user-settings\/(visual|preferences)$/;

const revisionOf = (count: number): string =>
  `v1:${'a'.repeat(32)}:${count.toString(16).padStart(64, '0')}`;

// Only the latest fake Core's requests count as the page's work.
let stopCountingRequests: (() => void) | undefined;

export function createFakeCore() {
  const documents = new Map<string, StoredDocument | null>();
  const generations = new Map<string, Record<ClearCategory, number>>();
  const generationsOf = (userId: string): Record<ClearCategory, number> => {
    let held = generations.get(userId);
    if (!held) {
      held = Object.fromEntries(CLEAR_CATEGORIES.map((key) => [key, 0])) as Record<
        ClearCategory,
        number
      >;
      generations.set(userId, held);
    }
    return held;
  };
  const header = (userId: string): string =>
    CLEAR_CATEGORIES.map((key) => `${key}=${generationsOf(userId)[key]}`).join(', ');
  const revisions = new Map<string, number>();
  const holds: Hold[] = [];
  const requests: CoreRequest[] = [];
  let inFlight = 0;
  let waiting = 0;
  let clock = Date.parse('2026-01-01T00:00:00Z');
  // A request being answered is work the page is waiting on; a held one is not, until released.
  stopCountingRequests?.();
  stopCountingRequests = addPendingWork(() => inFlight !== waiting);

  const core = {
    /** 'sync' serves the revisioned account-sync resource; 'v3' is a provider without it. */
    mode: 'sync' as 'sync' | 'v3',
    /** The signed-in session the browser's cookie names. */
    cookie: null as FakeUser | null,
    /** Every account-sync read fails with a server error while set. */
    failReads: false,
    /** Every settings write (PUT or account-sync apply) fails with a server error while set. */
    failWrites: false,
    /** Every request fails as a network error while set. */
    offline: false,
    /** Another device writes before every account-sync apply, so each one conflicts. */
    contendApplies: false,
    /** Runs as a request arrives, before the session it is answered for is taken. */
    beforeArrive: null as ((method: string, path: string) => void) | null,
    /** Requests it matches fail with a server error. */
    failing: null as ((request: CoreRequest) => boolean) | null,
    /** Every request naming an account is refused as account_mismatch while set, whatever it
     * names (Core disagreeing with the pin the session published). */
    refuseAccounts: false,
    /** A 409 user_data_erased carries no generation map, in its body or its header, while set
     * (an answer outside the contract: the client must read the generations again). */
    omitErasedMap: false,
    /** The gateway ends the session on the next response: it carries the session-expired
     * marker. Tests set `cookie` for how the session answers afterwards. */
    expireSession: false,
    requests,
    /** An account's clear generations as Core holds them. */
    generations(userId: string): Record<ClearCategory, number> {
      return { ...generationsOf(userId) };
    },
    /** A clear made on another device: deletes the categories' documents, bumps their
     * generations. */
    clear(userId: string, categories: readonly ClearCategory[] = CLEAR_CATEGORIES): void {
      const held = generationsOf(userId);
      for (const category of categories) held[category]++;
      if (categories.includes('settings'))
        for (const name of ['visual', 'preferences']) {
          const key = `${userId}/${name}`;
          if (!documents.has(key)) continue;
          clock += 1000;
          documents.set(key, null);
          revisions.set(key, (revisions.get(key) ?? 0) + 1);
        }
    },
    document(userId: string, name = 'visual'): Record<string, unknown> | null {
      return structuredClone(documents.get(`${userId}/${name}`)?.value ?? null);
    },
    /** Another device's write: replaces the document and moves its revision. */
    write(userId: string, value: Record<string, unknown> | null, name = 'visual'): void {
      const key = `${userId}/${name}`;
      clock += 1000;
      documents.set(
        key,
        value ? { value: structuredClone(value), updatedAt: new Date(clock).toISOString() } : null
      );
      revisions.set(key, (revisions.get(key) ?? 0) + 1);
    },
    hold(
      matches: (request: CoreRequest) => boolean,
      options: { snapshot?: boolean } = {}
    ): HeldRequest {
      let arrive!: (request: CoreRequest) => void;
      const arrived = new Promise<CoreRequest>((resolve) => {
        arrive = resolve;
      });
      const hold: Hold = {
        matches,
        snapshot: options.snapshot === true,
        claimed: false,
        released: false,
        arrive,
      };
      holds.push(hold);
      return {
        arrived,
        release: (after?: () => void) => {
          hold.released = true;
          hold.after = after;
          hold.resume?.();
        },
        get request() {
          return hold.request;
        },
      };
    },
    releaseAll(): void {
      for (const hold of holds) {
        hold.released = true;
        hold.resume?.();
      }
    },
    /** Resolves once the page has settled: no request but a held one is in flight, and the
     * page has nothing else queued that could send one (see pendingWork). */
    idle: settled,
    fetch: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const request =
        input instanceof Request
          ? input
          : new Request(new URL(String(input), window.location.origin), init);
      if (core.offline) throw new TypeError('Failed to fetch');
      inFlight++;
      try {
        const response = await answer(request);
        if (!core.expireSession) return response;
        core.expireSession = false;
        const headers = new Headers(response.headers);
        headers.set('X-Velvet-Session-Expired', 'true');
        return new Response(response.body, { status: response.status, headers });
      } finally {
        inFlight--;
      }
    },
  };

  const json = (status: number, body: unknown): Response =>
    new Response(JSON.stringify(body), {
      status,
      headers: { 'content-type': 'application/json' },
    });
  const failure = (status: number, code: string): Response =>
    json(status, { error: { code, message: code } });

  const respond = (request: CoreRequest): Response => {
    const user = request.account;
    if (request.path === '/auth/user')
      return json(
        200,
        core.cookie
          ? {
              authenticated: true,
              user: { ...core.cookie, accountPin: fakeAccountPin(core.cookie) },
            }
          : { authenticated: false }
      );
    if (request.path === '/api/v1/system/info')
      return json(200, {
        userData: { available: true, enabled: true, syncAvailable: core.mode === 'sync' },
      });
    if (!user) return failure(401, 'authentication_required');
    if (request.path === '/api/v1/user-data' && request.method === 'GET')
      return json(200, { clearGenerations: generationsOf(user) });
    // A write's clear generation is checked first (428, 400), before its account.
    const checked =
      (SETTINGS_PATH.test(request.path) && request.method !== 'GET') ||
      request.path === '/api/v1/account-sync/apply';
    const sent =
      request.path === '/api/v1/account-sync/apply'
        ? request.body?.clearGeneration
        : request.query.get('clearGeneration');
    if (checked && (sent === undefined || sent === null))
      return failure(428, 'clear_generation_required');
    const generation = typeof sent === 'string' && /^[0-9]{1,15}$/.test(sent) ? Number(sent) : sent;
    if (checked && (typeof generation !== 'number' || !Number.isSafeInteger(generation)))
      return failure(400, 'invalid_request');
    if (request.path === '/api/v1/account-sync/read' && request.body?.clearGeneration !== undefined)
      return failure(400, 'invalid_sync_request');
    // Core refuses a settings read or write made for another account than the session's.
    if (request.accountMatches === false) return failure(409, 'account_mismatch');
    if (checked && generation !== generationsOf(user).settings) {
      const target = request.body?.target;
      if (request.path.endsWith('/apply') && target?.kind !== 'setting')
        return failure(400, 'invalid_sync_request');
      return json(409, {
        error: {
          code: 'user_data_erased',
          message: 'user_data_erased',
          details: core.omitErasedMap
            ? {}
            : { category: 'settings', clearGenerations: generationsOf(user) },
        },
      });
    }
    if (request.path === '/api/v1/user-data' && request.method === 'DELETE') {
      const categories = request.query.get('categories');
      core.clear(user, categories ? (categories.split(',') as ClearCategory[]) : CLEAR_CATEGORIES);
      return new Response(null, { status: 204 });
    }
    if (core.failing?.(request)) return failure(500, 'internal_error');
    if (
      core.failWrites &&
      (request.method === 'PUT' || request.path === '/api/v1/account-sync/apply')
    )
      return failure(500, 'internal_error');
    const settings = request.path.match(SETTINGS_PATH);
    if (settings) {
      const key = `${user}/${settings[1]}`;
      if (request.method === 'GET') {
        const stored = documents.get(key);
        return stored ? json(200, stored) : failure(404, 'settings_not_found');
      }
      if (request.method === 'PUT') {
        core.write(user, request.body.value, settings[1]);
        return new Response(null, { status: 204 });
      }
    }
    if (
      request.path === '/api/v1/account-sync/read' ||
      request.path === '/api/v1/account-sync/apply'
    ) {
      if (core.mode !== 'sync') return failure(503, 'user_data_upgrade_required');
      const target = request.body.target;
      if (target?.kind !== 'setting') return failure(400, 'invalid_sync_request');
      const key = `${user}/${target.id}`;
      const revision = revisionOf(revisions.get(key) ?? 0);
      const current = documents.get(key) ?? null;
      if (request.path.endsWith('/read')) {
        if (core.failReads) return failure(500, 'internal_error');
        return json(200, {
          status: 'read',
          revision,
          value: current,
          clearGenerations: generationsOf(user),
        });
      }
      if (core.contendApplies) {
        core.write(user, current?.value ?? null, target.id);
        const moved = revisionOf(revisions.get(key) ?? 0);
        return json(200, {
          status: 'conflict',
          revision: moved,
          value: documents.get(key) ?? null,
          clearGenerations: generationsOf(user),
        });
      }
      if (request.body.expectedRevision !== revision)
        return json(200, {
          status: 'conflict',
          revision,
          value: current,
          clearGenerations: generationsOf(user),
        });
      core.write(user, request.body.value?.value ?? null, target.id);
      return json(200, {
        status: 'applied',
        revision: revisionOf(revisions.get(key) ?? 0),
        clearGenerations: generationsOf(user),
      });
    }
    return failure(404, 'not_found');
  };

  // Every user-data answer for an account reports its generations, refusals included.
  const withGenerations = (request: CoreRequest, response: Response): Response => {
    const userData =
      SETTINGS_PATH.test(request.path) ||
      request.path.startsWith('/api/v1/account-sync/') ||
      request.path === '/api/v1/user-data';
    if (!request.account || !userData || [401, 428, 400].includes(response.status)) return response;
    if (response.status === 409 && (!isErased(response) || core.omitErasedMap)) return response;
    const headers = new Headers(response.headers);
    headers.set('Velvet-Clear-Generations', header(request.account));
    // The account Core answered for: the pin of the session's access token.
    if (request.principal) headers.set('Velvet-Account', fakeAccountPin(request.principal));
    return new Response(response.body, { status: response.status, headers });
  };
  const erased = new WeakSet<Response>();
  const isErased = (response: Response) => erased.has(response);
  const answerOf = (request: CoreRequest): Response => {
    const response = respond(request);
    if (response.status === 409 && request.accountMatches !== false) erased.add(response);
    return withGenerations(request, response);
  };

  const answer = async (raw: Request): Promise<Response> => {
    const text = raw.method === 'GET' || raw.method === 'HEAD' ? '' : await raw.text();
    const url = new URL(raw.url);
    core.beforeArrive?.(raw.method, url.pathname);
    const expectedQuery = url.searchParams.get('expectedAccount');
    const arrivingAs = core.cookie;
    const request: CoreRequest = {
      method: raw.method,
      path: new URL(raw.url).pathname,
      query: url.searchParams,
      body: text ? JSON.parse(text) : null,
      account: arrivingAs?.id ?? null,
      principal: arrivingAs,
      signal: raw.signal,
      aborted: raw.signal.aborted,
    };
    raw.signal.addEventListener('abort', () => (request.aborted = true), { once: true });
    const expected =
      typeof request.body?.expectedAccount === 'string'
        ? request.body.expectedAccount
        : expectedQuery;
    if (typeof expected === 'string')
      request.accountMatches =
        !core.refuseAccounts && !!arrivingAs && expected === fakeAccountPin(arrivingAs);
    requests.push(request);
    const hold = holds.find((item) => !item.claimed && item.matches(request));
    if (!hold) {
      const response = answerOf(request);
      request.status = response.status;
      return response;
    }
    hold.claimed = true;
    hold.request = request;
    hold.arrive(request);
    const early = hold.snapshot ? answerOf(request) : null;
    waiting++;
    return new Promise<Response>((resolve, reject) => {
      let settled = false;
      const settle = () => {
        if (!settled) waiting--;
        settled = true;
      };
      const abort = () => {
        settle();
        reject(new DOMException('The operation was aborted.', 'AbortError'));
      };
      if (raw.signal.aborted) return abort();
      raw.signal.addEventListener('abort', abort, { once: true });
      hold.resume = () => {
        hold.resume = undefined;
        settle();
        raw.signal.removeEventListener('abort', abort);
        if (request.aborted) return abort();
        const response = early ?? answerOf(request);
        request.status = response.status;
        resolve(response);
        hold.after?.();
      };
      if (hold.released) hold.resume();
    });
  };

  return core;
}

export type FakeCore = ReturnType<typeof createFakeCore>;
