import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// Saved clips and saved searches belong to one signed-in account. A fake
// Core answers for whichever account the session cookie names when a request reaches it, says
// so in Velvet-Account, and refuses a write naming another account (409 account_mismatch). Every
// read and write is made for the account the person acted as, captured before any await: it is
// sent only while that account is still the current one here, it stops with it, and an answer
// made for another account is never used.

const accounts = {
  alice: { sub: 'alice', issuer: 'https://auth.test', accountPin: 'a'.repeat(64) },
  bob: { sub: 'bob', issuer: 'https://auth.test', accountPin: 'b'.repeat(64) },
};
type Name = keyof typeof accounts;
const subjectOf = (name: Name) => `oidc\0${accounts[name].issuer}\0${accounts[name].sub}`;

const categories = [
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
  'saved_searches',
  'clips',
];

const deferred = () => {
  let release!: () => void;
  const promise = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { promise, release };
};

let cookie: Name;
let mutations: string[];
let collectionReads: number;
let holdCapability: Promise<void> | null;
let holdList: Promise<void> | null;
let atLimit: boolean;

const abortable = (signal: AbortSignal, hold: Promise<void>) =>
  new Promise<void>((resolve, reject) => {
    if (signal.aborted) reject(signal.reason);
    signal.addEventListener('abort', () => reject(signal.reason), { once: true });
    void hold.then(resolve);
  });

const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const request = input instanceof Request ? input : new Request(String(input), init);
  const url = new URL(request.url);
  const user = accounts[cookie];
  const headers = { 'Velvet-Account': user.accountPin };
  if (url.pathname === '/api/v1/system/info') {
    if (holdCapability) await holdCapability;
    return Response.json({
      userData: {
        available: true,
        enabled: true,
        syncAvailable: true,
        savedSearchesAvailable: true,
        clipsAvailable: true,
      },
    });
  }
  const expected = url.searchParams.get('expectedAccount');
  if (expected !== null && expected !== user.accountPin)
    return Response.json(
      { error: { code: 'account_mismatch', message: 'Another account.' } },
      { status: 409, headers }
    );
  if (request.method === 'GET' && url.pathname === '/api/v1/user-data') {
    const clearGenerations = Object.fromEntries(categories.map((category) => [category, 1]));
    return Response.json({ clearGenerations }, { headers });
  }
  const collection = url.pathname.match(/^\/api\/v1\/(clips|saved-searches)(?:\/([^/]+))?$/);
  if (!collection) throw new Error(`Unexpected ${request.method} ${url.pathname}`);
  const [, kind, id] = collection;
  if (request.method === 'GET') {
    collectionReads++;
    if (holdList) await abortable(request.signal, holdList);
    const at = '2026-11-19T12:00:00Z';
    const items =
      kind === 'clips'
        ? [
            {
              id: `${cookie}-clip`,
              sceneId: 'scene-1',
              startMs: 0,
              endMs: 1000,
              name: `${cookie}'s clip`,
              createdAt: at,
              updatedAt: at,
            },
          ]
        : [
            {
              id: `${cookie}-search`,
              name: `${cookie}'s search`,
              page: 'scenes',
              query: '',
              filters: {},
              createdAt: at,
              updatedAt: at,
            },
          ];
    return Response.json({ items }, { headers });
  }
  if (atLimit && request.method === 'PUT')
    return Response.json(
      {
        error: {
          code: kind === 'clips' ? 'clip_limit_reached' : 'saved_search_limit_reached',
          message: 'The account already holds as many of these as it can.',
          details: {
            category: kind === 'clips' ? 'clips' : 'saved_searches',
            limit: kind === 'clips' ? 500 : 100,
          },
        },
      },
      { status: 409, headers }
    );
  mutations.push(`${request.method} ${kind}/${id} as ${cookie} naming ${expected}`);
  if (request.method === 'DELETE') return new Response(null, { status: 204, headers });
  const body = (await request.json()) as Record<string, unknown>;
  const at = '2026-11-19T12:00:00Z';
  return Response.json({ id, ...body, createdAt: at, updatedAt: at }, { headers });
};

const load = async () => ({
  sync: await import('../../../modules/user-data/accountSync'),
  clips: await import('../clipsSdk'),
  searches: await import('../savedSearchesSdk'),
  query: await import('../../query/client'),
  keys: (await import('../../query/keys')).queryKeys,
});
let page: Awaited<ReturnType<typeof load>>;

beforeEach(async () => {
  vi.resetModules();
  vi.stubGlobal('crypto', webcrypto);
  localStorage.clear();
  cookie = 'alice';
  mutations = [];
  collectionReads = 0;
  holdCapability = null;
  holdList = null;
  atLimit = false;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  page = await load();
  page.sync.observeOfflineAccount(subjectOf('alice'), accounts.alice.accountPin);
});

afterEach(() => {
  page.sync.retireOfflineAccount();
  vi.unstubAllGlobals();
});

// Bob signs in in this tab: the session now names Bob, and this tab adopts him.
const adoptBob = () => {
  cookie = 'bob';
  page.sync.observeOfflineAccount(subjectOf('bob'), accounts.bob.accountPin);
};

const clip = { sceneId: 'scene-1', startMs: 0, endMs: 1000, name: "Alice's clip" };
const search = { name: "Alice's search", page: 'scenes' as const, query: '', filters: {} };

const writes = [
  ['a clip save', () => page.clips.putClip('clip-1', clip, page.sync.captureAccount())],
  ['a clip delete', () => page.clips.deleteClip('clip-1', page.sync.captureAccount())],
  [
    'a saved-search save',
    () => page.searches.putSavedSearch('search-1', search, page.sync.captureAccount()),
  ],
  [
    'a saved-search delete',
    () => page.searches.deleteSavedSearch('search-1', page.sync.captureAccount()),
  ],
] as const;

describe.each(writes)('%s', (_name, write) => {
  it('is made for the account signed in when the person made it', async () => {
    await write();
    expect(mutations).toHaveLength(1);
    expect(mutations[0]).toMatch(new RegExp(`as alice naming ${accounts.alice.accountPin}$`));
  });

  it('is never sent for the next account adopted while its capability check waits', async () => {
    const capability = deferred();
    holdCapability = capability.promise;
    const writing = write();
    // Alice clicked; before the capability check answers, this tab adopts Bob's session.
    adoptBob();
    capability.release();

    await expect(writing).rejects.toBeInstanceOf(page.sync.AccountChangedError);
    expect(mutations).toEqual([]);
  });
});

const reads = [
  ['the clip list', () => page.clips.listClips(page.sync.captureAccount())],
  ['the saved-search list', () => page.searches.listSavedSearches(page.sync.captureAccount())],
] as const;

describe.each(reads)('%s', (_name, read) => {
  it("answers the signed-in account's own items", async () => {
    const items = (await read()) as Array<{ name: string }>;
    expect(items.map((item) => item.name)).toEqual([expect.stringMatching(/^alice's/)]);
  });

  it('refuses an answer Core made for another account, and the tab checks its session', async () => {
    const checks = vi.fn();
    window.addEventListener('velvet-account-check', checks);
    // Another tab signed Bob in: the shared cookie names him before this tab hears of it.
    cookie = 'bob';

    await expect(read()).rejects.toBeInstanceOf(page.sync.AccountChangedError);
    expect(checks).toHaveBeenCalled();
    window.removeEventListener('velvet-account-check', checks);
  });

  it('stops when the account it was made for is retired, and never answers', async () => {
    const list = deferred();
    holdList = list.promise;
    const reading = read();
    await vi.waitFor(() => expect(collectionReads).toBe(1));
    adoptBob();
    list.release();

    await expect(reading).rejects.toBeTruthy();
  });

  it('is not sent for an account that is no longer the current one', async () => {
    const token = page.sync.captureAccount();
    adoptBob();
    const before = collectionReads;
    await expect(
      _name === 'the clip list'
        ? page.clips.listClips(token)
        : page.searches.listSavedSearches(token)
    ).rejects.toBeInstanceOf(page.sync.AccountChangedError);
    expect(collectionReads).toBe(before);
  });
});

describe('a write past the account limit', () => {
  it.each([
    [
      'a clip',
      () => page.clips.putClip('clip-501', clip, page.sync.captureAccount()),
      'clip_limit_reached',
    ],
    [
      'a saved search',
      () => page.searches.putSavedSearch('search-101', search, page.sync.captureAccount()),
      'saved_search_limit_reached',
    ],
  ] as const)(
    'refuses %s with its limit and leaves user data available',
    async (_name, write, code) => {
      atLimit = true;
      await expect(write()).rejects.toMatchObject({ code, status: 409 });
      expect(page.query.queryClient.getQueryData(page.keys.userDataCapability())).not.toBe(false);
      // Every other user-data call still goes out.
      atLimit = false;
      await expect(page.clips.listClips(page.sync.captureAccount())).resolves.toHaveLength(1);
    }
  );
});
