import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { queryClient } from '../../platform/query/client';
import { accountSubject } from '../../platform/query/accountSubject';
import {
  accountStorageKey,
  clearGenerationsStorageKey,
  resolveCurrentAccountBucket,
  subjectDigest,
  type AccountBucket,
} from '../../modules/user-data/accountBuckets';
import {
  AccountChangedError,
  observeOfflineAccount,
  retireOfflineAccount,
} from '../../modules/user-data/accountSync';
import {
  inUserDataHome,
  lastUserDataHomeFor,
  resetUserDataHome,
  resolveUserDataHome,
} from '../../modules/user-data/userDataHome';
import {
  clearGenerationsLearned,
  readClearGenerations,
  resetClearGenerations,
} from '../../modules/user-data/clearGenerations';
import { clearBrowserReleaseFollowing } from '../../modules/user-data/releaseFollowing';
import { clearBrowserRecommendationFeedback } from '../../modules/user-data/recommendationFeedback';
import { clearRecommendationExposure } from '../../modules/user-data/recommendationExposure';
import {
  clearViewingHistoryOf,
  LEGACY_VIEWING_HISTORY_STORAGE_KEY,
} from '../../modules/user-data/viewingHistory';
import { LOCAL_USER_DATA_COLLECTION_KEYS } from '../../modules/user-data/localUserDataCollections';
import { clearAccountUserData, eraseAccountUserData } from '../clearAccountData';
import {
  addPerformerToFavorites,
  addToFavorites,
  clearFavorites,
  removeFromFavorites,
  removePerformerFromFavorites,
} from '../favorites';
import { clearAllPlaybackProgress } from '../playbackUtils';

// Clearing or changing one account's data never touches another account's. A fake
// gateway and Core act for whichever account the shared session cookie names when Core reads a
// request, as the real ones do, and Core refuses a removal whose expectedAccount names another
// account (409 account_mismatch) before anything changes. Another account signs in either here
// (this tab learns of it) or in another tab (only the cookie changes). Deferred gates hold one
// request in flight while that happens.
//
// Core also enforces clear generations: GET /api/v1/user-data answers the account's
// generations, every user-data answer carries Velvet-Clear-Generations, a favorite write without
// its category's clearGeneration answers 428 (before expectedAccount), and one made against
// another generation answers 409 user_data_erased and changes nothing. A clear bumps what it
// clears; `clearElsewhere` is a clear made on another device.

type Name = 'alice' | 'bob';
const users: Record<Name, { id: string; sub: string; issuer: string; accountPin: string }> = {
  alice: { id: 'alice', sub: 'alice', issuer: 'https://auth.test', accountPin: 'a'.repeat(64) },
  bob: { id: 'bob', sub: 'bob', issuer: 'https://auth.test', accountPin: 'b'.repeat(64) },
};
const subject = (name: Name) => accountSubject(users[name])!;
const digestOf = (name: Name | null) => (name ? subjectDigest(subject(name)) : null);

interface Deferred {
  promise: Promise<void>;
  resolve: () => void;
}
const deferred = (): Deferred => {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
};

const coreOf = (scenes = 1) => ({
  scenes: Array.from({ length: scenes }, (_, index) => ({
    libraryId: 'library',
    sceneId: `scene-${index + 1}`,
  })),
  entities: {
    performers: ['performer-1'],
    studios: ['studio-1'],
    tags: ['tag-1'],
  } as Record<string, string[]>,
  history: ['history-1'],
  resume: ['scene-1'],
});
const emptyCore = () => ({
  scenes: [],
  entities: { performers: [], studios: [], tags: [] },
  history: [],
  resume: [],
});
const CATEGORIES = [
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
type Category = (typeof CATEGORIES)[number];
const FAVORITE_CATEGORIES: Category[] = [
  'scene_favorites',
  'entity_favorites.performers',
  'entity_favorites.studios',
  'entity_favorites.tags',
];
const zeroGenerations = () =>
  Object.fromEntries(CATEGORIES.map((key) => [key, 0])) as Record<Category, number>;

interface Gate {
  gate: Deferred;
  arrived: Deferred;
  // Core reads the cookie only once the gate opens: the cookie switched in transit.
  late: boolean;
}

let gateway: {
  cookie: Name | null;
  userDataAvailable: boolean;
  core: Record<Name, ReturnType<typeof coreOf>>;
  gates: Map<string, Gate>;
  // Destructive requests Core applied, and refused, with the account it acted for.
  applied: string[];
  refused: string[];
  pagesListed: number;
  generations: Record<Name, Record<Category, number>>;
  // The categories of each DELETE /api/v1/user-data (null: everything).
  erased: Array<string | null>;
  // Writes Core refused for a clear (409 user_data_erased).
  erasedWrites: string[];
  // Favorite adds that reached Core.
  adds: string[];
};

/** Clears categories of an account in Core, as a clear made on another device would. */
const clearElsewhere = (name: Name, categories: readonly Category[]) => {
  const core = gateway.core[name];
  for (const category of categories) {
    gateway.generations[name][category]++;
    if (category === 'scene_favorites') core.scenes = [];
    if (category === 'history') core.history = [];
    if (category === 'resume') core.resume = [];
    const kind = category.startsWith('entity_favorites.') ? category.slice(17) : null;
    if (kind) core.entities[kind] = [];
  }
};
const headerOf = (name: Name) =>
  CATEGORIES.map((key) => `${key}=${gateway.generations[name][key]}`).join(', ');

const abortError = () => new DOMException('The operation was aborted.', 'AbortError');
const SCENE_FAVORITE = /^\/api\/v1\/libraries\/([^/]+)\/scenes\/([^/]+)\/favorite$/;
const ENTITY_FAVORITES = /^\/api\/v1\/favorites\/(performers|studios|tags)$/;
const ENTITY_FAVORITE = /^\/api\/v1\/favorites\/(performers|studios|tags)\/([^/]+)$/;

// Every user-data answer for an account reports its generations, as Core does.
const handle = (method: string, url: URL, account: Name | null): Response => {
  const response = answer(method, url, account);
  const path = url.pathname;
  if (
    !account ||
    path === '/auth/user' ||
    path === '/api/v1/system/info' ||
    [401, 428, 503].includes(response.status) ||
    (response.status === 409 && response.headers.get('x-account-mismatch'))
  )
    return response;
  const headers = new Headers(response.headers);
  headers.delete('x-account-mismatch');
  headers.set('Velvet-Clear-Generations', headerOf(account));
  // The account Core answered for, as its account pin.
  headers.set('Velvet-Account', users[account].accountPin);
  return new Response(response.body, { status: response.status, headers });
};

const erasedAnswer = (account: Name, category: Category) =>
  Response.json(
    {
      error: {
        code: 'user_data_erased',
        message: 'The data was cleared.',
        details: { category, clearGenerations: gateway.generations[account] },
      },
    },
    { status: 409 }
  );

const answer = (method: string, url: URL, account: Name | null): Response => {
  const path = url.pathname;
  if (method === 'GET' && path === '/auth/user')
    return Response.json(
      account ? { authenticated: true, user: users[account] } : { authenticated: false }
    );
  if (method === 'GET' && path === '/api/v1/system/info')
    return Response.json({ userData: { available: gateway.userDataAvailable, enabled: true } });
  if (!account) return Response.json({ error: { code: 'unauthenticated' } }, { status: 401 });
  if (!gateway.userDataAvailable)
    return Response.json(
      { error: { code: 'user_data_unavailable', message: 'User data is unavailable.' } },
      { status: 503 }
    );
  if (method === 'GET' && path === '/api/v1/user-data')
    return Response.json({ clearGenerations: gateway.generations[account] });
  // A write names its category's generation, checked for presence before its account.
  const favoritePath = path.match(SCENE_FAVORITE) ?? path.match(ENTITY_FAVORITE);
  const writing = favoritePath && (method === 'PUT' || method === 'DELETE');
  const category: Category | null = !writing
    ? null
    : path.match(SCENE_FAVORITE)
      ? 'scene_favorites'
      : (`entity_favorites.${favoritePath![1]}` as Category);
  const sent = url.searchParams.get('clearGeneration');
  if (category && sent === null)
    return Response.json(
      { error: { code: 'clear_generation_required', message: 'Missing.' } },
      { status: 428 }
    );
  // Core compares a write's account with the session's before the plugin is invoked.
  const expected = url.searchParams.get('expectedAccount');
  if (method !== 'GET' && expected !== null && expected !== users[account].accountPin) {
    gateway.refused.push(`${method} ${path} as ${account}`);
    return Response.json(
      { error: { code: 'account_mismatch', message: 'Another account.' } },
      { status: 409, headers: { 'x-account-mismatch': 'true' } }
    );
  }
  // The plugin applies a write only under its category's current generation.
  if (category && Number(sent) !== gateway.generations[account][category]) {
    gateway.erasedWrites.push(`${method} ${path} as ${account}`);
    return erasedAnswer(account, category);
  }
  if (method === 'DELETE') gateway.applied.push(`${method} ${path} as ${account}`);
  const core = gateway.core[account];
  if (method === 'GET' && path === '/api/v1/favorites') {
    gateway.pagesListed++;
    const start = Number(url.searchParams.get('cursor') ?? 0);
    const limit = Number(url.searchParams.get('limit') ?? 50);
    const page = core.scenes.slice(start, start + limit);
    return Response.json({
      items: page.map(({ libraryId, sceneId }) => ({
        createdAt: '2026-11-01T00:00:00.000Z',
        scene: { id: sceneId, libraryId, title: sceneId, performers: [], studios: [], tags: [] },
      })),
      nextCursor: start + limit < core.scenes.length ? String(start + limit) : null,
    });
  }
  const kindList = path.match(ENTITY_FAVORITES);
  if (method === 'GET' && kindList)
    return Response.json({
      items: core.entities[kindList[1]].map((id) => ({
        id,
        name: id,
        createdAt: '2026-11-01T00:00:00.000Z',
      })),
    });
  const favorite = path.match(SCENE_FAVORITE);
  if (method === 'DELETE' && favorite) {
    core.scenes = core.scenes.filter(
      (scene) => scene.libraryId !== favorite[1] || scene.sceneId !== favorite[2]
    );
    return new Response(null, { status: 204 });
  }
  if (method === 'DELETE' && kindList) {
    clearElsewhere(account, [`entity_favorites.${kindList[1]}` as Category]);
    return new Response(null, { status: 204 });
  }
  const entity = path.match(ENTITY_FAVORITE);
  if (method === 'DELETE' && entity) {
    core.entities[entity[1]] = core.entities[entity[1]].filter((id) => id !== entity[2]);
    return new Response(null, { status: 204 });
  }
  if (method === 'PUT' && favorite) {
    if (!core.scenes.some((scene) => scene.sceneId === favorite[2]))
      core.scenes.push({ libraryId: favorite[1], sceneId: favorite[2] });
    return new Response(null, { status: 204 });
  }
  if (method === 'PUT') gateway.adds.push(`${path} as ${account}`);
  if (method === 'PUT' && entity) {
    if (!core.entities[entity[1]].includes(entity[2])) core.entities[entity[1]].push(entity[2]);
    return new Response(null, { status: 204 });
  }
  if (method === 'DELETE' && path === '/api/v1/history') {
    clearElsewhere(account, ['history']);
    return new Response(null, { status: 204 });
  }
  if (method === 'DELETE' && path === '/api/v1/user-data') {
    const categories = url.searchParams.get('categories');
    gateway.erased.push(categories);
    if (categories) clearElsewhere(account, categories.split(',') as Category[]);
    else {
      gateway.core[account] = emptyCore();
      for (const key of CATEGORIES) gateway.generations[account][key]++;
    }
    return new Response(null, { status: 204 });
  }
  throw new Error(`Unexpected request ${method} ${path}`);
};

const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const request = input instanceof Request ? input : null;
  const url = new URL(request ? request.url : String(input), location.origin);
  const method = (init?.method ?? request?.method ?? 'GET').toUpperCase();
  const signal = init?.signal ?? request?.signal;
  signal?.throwIfAborted();
  // A request acts for the account its cookie named when it was sent, unless it is held to be
  // read later.
  let account = gateway.cookie;
  const key = `${method} ${url.pathname}`;
  const held = gateway.gates.get(key);
  if (held) {
    gateway.gates.delete(key);
    held.arrived.resolve();
    await new Promise<void>((resolve, reject) => {
      signal?.addEventListener('abort', () => reject(abortError()), { once: true });
      void held.gate.promise.then(resolve);
    });
    if (held.late) account = gateway.cookie;
  }
  return handle(method, url, account);
};

/** Holds the next `key` request in flight until the returned release is called. With `late`,
 * Core reads the cookie only once it is released. */
const hold = (key: string, late = false) => {
  const entry = { gate: deferred(), arrived: deferred(), late };
  gateway.gates.set(key, entry);
  return { arrived: entry.arrived.promise, release: entry.gate.resolve };
};

const signInHere = (name: Name | null) => {
  gateway.cookie = name;
  observeOfflineAccount(name ? subject(name) : null, name ? users[name].accountPin : null);
};
const signInElsewhere = (name: Name | null) => {
  gateway.cookie = name;
};

// Every browser bucket a clear removes, for one account (null: signed-out use).
const bucketKeys = async (name: Name | null) => {
  const digest = await digestOf(name);
  return {
    local: [
      accountStorageKey('velvet.userData.releaseFollowing.v1', digest),
      accountStorageKey('velvet.recommendationFeedback.v1', digest),
      accountStorageKey('favorites', digest),
      accountStorageKey(LOCAL_USER_DATA_COLLECTION_KEYS.viewingHistory, digest),
      accountStorageKey(LOCAL_USER_DATA_COLLECTION_KEYS.playbackProgress, digest),
    ],
    session: [
      accountStorageKey('velvet.recommendationExposure.v1', digest),
      accountStorageKey('favoritesCache', digest),
    ],
  };
};
const collectionRow = (id: string, data: object) => ({
  [id]: { versionKey: `${id}-version`, data },
});
const seedBuckets = async (name: Name | null) => {
  const keys = await bucketKeys(name);
  const owner = name ?? 'signed-out';
  localStorage.setItem(
    keys.local[0],
    JSON.stringify({ follows: [], items: [], choices: { [`${owner}Video`]: 'wanted' } })
  );
  localStorage.setItem(
    keys.local[1],
    JSON.stringify([
      {
        action: 'dismiss',
        kind: 'scene',
        id: `${owner}-scene`,
        libraryId: 'library',
        updatedAt: '2026-11-01T00:00:00.000Z',
      },
    ])
  );
  localStorage.setItem(
    keys.local[2],
    JSON.stringify({
      scenes: [],
      performers: [
        { id: 'performer-1', name: 'Performer', addedAt: 1 },
        { id: owner, name: owner, addedAt: 2 },
      ],
    })
  );
  localStorage.setItem(
    keys.local[3],
    JSON.stringify(
      collectionRow(`${owner}-view`, {
        id: `${owner}-view`,
        sceneId: `${owner}-scene`,
        viewedAt: 1,
      })
    )
  );
  localStorage.setItem(
    keys.local[4],
    JSON.stringify(
      collectionRow(`${owner}-scene`, {
        sceneId: `${owner}-scene`,
        positionSeconds: 42,
        updatedAt: 1,
      })
    )
  );
  sessionStorage.setItem(keys.session[0], JSON.stringify({ [`library:${owner}`]: Date.now() }));
  sessionStorage.setItem(keys.session[1], JSON.stringify({ scenes: [], performers: [] }));
  // The browser collections outlive a test; they learn of the seeded rows as of another tab's.
  for (const key of [keys.local[3], keys.local[4]])
    window.dispatchEvent(
      new StorageEvent('storage', {
        key,
        newValue: localStorage.getItem(key),
        storageArea: localStorage,
      })
    );
};
const storedBuckets = async (name: Name | null) => {
  const keys = await bucketKeys(name);
  return [
    ...keys.local.map((key) => [key, localStorage.getItem(key)]),
    ...keys.session.map((key) => [key, sessionStorage.getItem(key)]),
  ];
};
const COLLECTIONS = [
  LOCAL_USER_DATA_COLLECTION_KEYS.viewingHistory,
  LOCAL_USER_DATA_COLLECTION_KEYS.playbackProgress,
];
// Whether every bucket of the account is gone (a collection may keep an empty map).
const cleared = async (name: Name | null) =>
  (await storedBuckets(name)).every(
    ([key, value]) =>
      value === null ||
      (COLLECTIONS.some((collection) => key!.startsWith(collection)) &&
        Object.keys(JSON.parse(value)).length === 0)
  );

const appliedAs = (name: Name) => gateway.applied.filter((line) => line.endsWith(` as ${name}`));
// The clear generations this browser keeps in an account's bucket (shared by its tabs).
const storedGenerations = (digest: string | null) => {
  const stored = localStorage.getItem(clearGenerationsStorageKey(digest));
  return stored ? (JSON.parse(stored).generations as Record<string, number>) : null;
};

let bobBefore: unknown;
let signedOutBefore: unknown;

beforeEach(async () => {
  vi.stubGlobal('crypto', webcrypto);
  localStorage.clear();
  sessionStorage.clear();
  queryClient.clear();
  resetUserDataHome();
  retireOfflineAccount();
  resetClearGenerations();
  gateway = {
    cookie: null,
    userDataAvailable: true,
    core: { alice: coreOf(), bob: coreOf() },
    gates: new Map(),
    applied: [],
    refused: [],
    pagesListed: 0,
    generations: { alice: zeroGenerations(), bob: zeroGenerations() },
    erased: [],
    erasedWrites: [],
    adds: [],
  };
  vi.spyOn(globalThis, 'fetch').mockImplementation(fakeFetch);
  await seedBuckets('alice');
  await seedBuckets('bob');
  await seedBuckets(null);
  bobBefore = await storedBuckets('bob');
  signedOutBefore = await storedBuckets(null);
});

afterEach(() => {
  retireOfflineAccount();
  queryClient.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// Alice's bucket, captured as a clear for her starts.
const aliceClearStarts = async (): Promise<AccountBucket> => {
  signInHere('alice');
  return resolveCurrentAccountBucket();
};

const expectBobUntouched = async () => {
  expect(await storedBuckets('bob')).toEqual(bobBefore);
  expect(gateway.core.bob).toEqual(coreOf());
  expect(gateway.generations.bob).toEqual(zeroGenerations());
  expect(appliedAs('bob')).toEqual([]);
};

describe('a clear of all user data', () => {
  it('clears everything of the signed-in account and nothing of another', async () => {
    const bucket = await aliceClearStarts();

    await clearAccountUserData(bucket);

    expect(await cleared('alice')).toBe(true);
    expect(gateway.core.alice).toEqual(emptyCore());
    // One erase of everything: Core's favorites and history go with it, with no request each.
    expect(appliedAs('alice')).toEqual(['DELETE /api/v1/user-data as alice']);
    expect(gateway.erased).toEqual([null]);
    expect(gateway.pagesListed).toBe(0);
    await expectBobUntouched();
    expect(await storedBuckets(null)).toEqual(signedOutBefore);
  });

  it('adopts every generation the erase reports before it lets writes go again', async () => {
    const bucket = await aliceClearStarts();
    const held = hold('DELETE /api/v1/user-data');
    const clearing = clearAccountUserData(bucket);
    await held.arrived;

    // A favorite added while the clear runs is dropped here: nothing is sent for it.
    await addPerformerToFavorites({ id: 'performer-9', name: 'Performer 9' });
    expect(gateway.adds).toEqual([]);
    held.release();
    await clearing;

    expect(gateway.core.alice).toEqual(emptyCore());
    expect(gateway.erasedWrites).toEqual([]);
    expect(storedGenerations(await digestOf('alice'))).toEqual(
      Object.fromEntries(CATEGORIES.map((key) => [key, 1]))
    );
    // Afterwards a write carries the new generation and Core applies it.
    await addPerformerToFavorites({ id: 'performer-9', name: 'Performer 9' });
    expect(gateway.adds).toEqual(['/api/v1/favorites/performers/performer-9 as alice']);
    expect(gateway.core.alice.entities.performers).toEqual(['performer-9']);
    await expectBobUntouched();
  });

  it('keeps the collection home when Core does not support the account erase endpoint', async () => {
    signInHere('alice');
    const bucket = await resolveCurrentAccountBucket();
    await resolveUserDataHome();
    await inUserDataHome(
      () => undefined,
      () => undefined,
      { collection: 'preferences' }
    );
    const fetchBefore = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation((input, init) => {
      if (
        input instanceof Request &&
        input.method === 'DELETE' &&
        new URL(input.url).pathname === '/api/v1/user-data'
      )
        return Promise.resolve(
          Response.json({ error: { code: 'user_data_upgrade_required' } }, { status: 503 })
        );
      return fetchBefore(input, init);
    });

    await eraseAccountUserData(bucket);

    expect(await resolveUserDataHome()).toBe('core');
    expect(lastUserDataHomeFor(bucket.digest, 'preferences')).toBe('core');
  });

  it('clears everything of signed-out use, resume positions included, and nothing else', async () => {
    localStorage.setItem(LEGACY_VIEWING_HISTORY_STORAGE_KEY, '[]');
    signInHere(null);
    const bucket = await resolveCurrentAccountBucket();
    expect(bucket.digest).toBeNull();

    await clearAccountUserData(bucket);

    expect(await cleared(null)).toBe(true);
    expect(localStorage.getItem(LEGACY_VIEWING_HISTORY_STORAGE_KEY)).toBeNull();
    expect(gateway.applied).toEqual([]);
    await expectBobUntouched();
    expect(gateway.core.alice).toEqual(coreOf());
    expect(await cleared('alice')).toBe(false);
  });

  it('clears the browser resume positions of a sign-in whose Core holds no user data', async () => {
    gateway.userDataAvailable = false;
    const bucket = await aliceClearStarts();

    await clearAccountUserData(bucket);

    expect(await cleared('alice')).toBe(true);
    await expectBobUntouched();
  });

  // Each server step of the clear, held in flight while another account signs in: the session
  // lookup and the one erase (Core's favorites and history go with it).
  const steps = ['GET /auth/user', 'DELETE /api/v1/user-data'];

  it.each(steps)(
    'stops without touching the new account when it signs in here during %s',
    async (step) => {
      const bucket = await aliceClearStarts();
      const held = hold(step);
      const clearing = clearAccountUserData(bucket);
      await held.arrived;

      signInHere('bob');
      held.release();

      await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
      await expectBobUntouched();
      expect(await storedBuckets(null)).toEqual(signedOutBefore);
    }
  );

  // Another tab's sign-in after the session lookup answered: the erase then names Alice, and Core
  // refuses it for Bob's cookie.
  it.each(['GET /auth/user'])(
    'stops without touching the new account when it signs in in another tab during %s',
    async (step) => {
      const bucket = await aliceClearStarts();
      const held = hold(step);
      const clearing = clearAccountUserData(bucket);
      await held.arrived;

      signInElsewhere('bob');
      held.release();

      await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
      await expectBobUntouched();
      expect(await storedBuckets(null)).toEqual(signedOutBefore);
    }
  );

  // The cookie switches after the clear's last check, before Core reads the request: Core
  // refuses it for the account it was made for.
  // The erase is the last server step: an account that signs in in another tab once Core acted
  // for Alice changes nothing of the clear, which keeps to Alice.
  it('finishes for its own account when another tab signs in once the erase was applied', async () => {
    const bucket = await aliceClearStarts();
    const held = hold('DELETE /api/v1/user-data');
    const clearing = clearAccountUserData(bucket);
    await held.arrived;

    signInElsewhere('bob');
    held.release();
    await clearing;

    expect(appliedAs('alice')).toEqual(['DELETE /api/v1/user-data as alice']);
    expect(await cleared('alice')).toBe(true);
    await expectBobUntouched();
    expect(await storedBuckets(null)).toEqual(signedOutBefore);
  });

  it.each(['DELETE /api/v1/user-data'])(
    'Core refuses %s once another tab signed in after the last check',
    async (step) => {
      const bucket = await aliceClearStarts();
      const held = hold(step, true);
      const clearing = clearAccountUserData(bucket);
      await held.arrived;

      signInElsewhere('bob');
      held.release();

      await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
      expect(gateway.refused).toContain(`${step} as bob`);
      await expectBobUntouched();
    }
  );

  it('never clears signed-out use when the account signs out during the clear', async () => {
    const bucket = await aliceClearStarts();
    const held = hold('DELETE /api/v1/user-data');
    const clearing = clearAccountUserData(bucket);
    await held.arrived;

    signInHere(null);
    held.release();

    await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
    expect(await storedBuckets(null)).toEqual(signedOutBefore);
    await expectBobUntouched();
  });
});

// Each helper, given Alice's bucket as the clear started, while Bob signs in before it acts.
describe('each clear helper keeps to the account it is given', () => {
  it.each([
    ['clearBrowserReleaseFollowing', clearBrowserReleaseFollowing],
    ['clearBrowserRecommendationFeedback', clearBrowserRecommendationFeedback],
    ['clearRecommendationExposure', clearRecommendationExposure],
  ] as const)('%s removes nothing once another account signed in', async (_name, helper) => {
    const bucket = await aliceClearStarts();
    const aliceBefore = await storedBuckets('alice');
    signInHere('bob');

    expect(() => helper(bucket)).toThrow(AccountChangedError);

    expect(await storedBuckets('alice')).toEqual(aliceBefore);
    await expectBobUntouched();
  });

  const serverHelpers = [
    ['eraseAccountUserData', eraseAccountUserData, 'GET /auth/user'],
    ['clearFavorites', clearFavorites, 'DELETE /api/v1/user-data'],
    ['clearViewingHistoryOf', clearViewingHistoryOf, 'GET /auth/user'],
  ] as const;

  it.each(serverHelpers)(
    '%s sends nothing for another account that signs in here while it runs',
    async (_name, helper, step) => {
      const bucket = await aliceClearStarts();
      const held = hold(step);
      const clearing = helper(bucket);
      await held.arrived;

      signInHere('bob');
      held.release();

      await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
      await expectBobUntouched();
    }
  );

  // This tab has not heard of it: the helper's own session lookup finds the other account.
  it.each(serverHelpers)(
    '%s sends nothing for another account that signed in in another tab before it ran',
    async (_name, helper) => {
      const bucket = await aliceClearStarts();
      signInElsewhere('bob');

      await expect(helper(bucket)).rejects.toBeInstanceOf(AccountChangedError);
      await expectBobUntouched();
    }
  );

  it('Core refuses the favorites clear once another tab signed in after the last check', async () => {
    const bucket = await aliceClearStarts();
    const held = hold('DELETE /api/v1/user-data', true);
    const clearing = clearFavorites(bucket);
    await held.arrived;

    signInElsewhere('bob');
    held.release();

    await expect(clearing).rejects.toBeInstanceOf(AccountChangedError);
    expect(gateway.refused).toEqual(['DELETE /api/v1/user-data as bob']);
    await expectBobUntouched();
  });

  // Older builds listed every page of scene favorites and removed each; one categories clear replaces that.
  it('clearFavorites clears every favorite category in one request, without listing', async () => {
    gateway.core.alice = coreOf(120);
    const bucket = await aliceClearStarts();

    await clearFavorites(bucket);

    expect(gateway.pagesListed).toBe(0);
    expect(gateway.erased).toEqual([FAVORITE_CATEGORIES.join(',')]);
    expect(appliedAs('alice')).toEqual(['DELETE /api/v1/user-data as alice']);
    expect(gateway.core.alice.scenes).toEqual([]);
    expect(gateway.core.alice.entities).toEqual({ performers: [], studios: [], tags: [] });
    // History, resume and the other categories are untouched, and only favorites were bumped.
    expect(gateway.core.alice.history).toEqual(['history-1']);
    expect(gateway.generations.alice).toEqual({
      ...zeroGenerations(),
      ...Object.fromEntries(FAVORITE_CATEGORIES.map((key) => [key, 1])),
    });
    expect(storedGenerations(await digestOf('alice'))).toMatchObject(
      Object.fromEntries(FAVORITE_CATEGORIES.map((key) => [key, 1]))
    );
    await expectBobUntouched();
  });

  it('clearViewingHistoryOf adopts the history generation its clear reports', async () => {
    const bucket = await aliceClearStarts();

    await clearViewingHistoryOf(bucket);

    expect(appliedAs('alice')).toEqual(['DELETE /api/v1/history as alice']);
    expect(gateway.generations.alice.history).toBe(1);
    expect(storedGenerations(await digestOf('alice'))?.history).toBe(1);
    await expectBobUntouched();
  });

  it.each([
    ['clearFavorites', clearFavorites],
    ['clearViewingHistoryOf', clearViewingHistoryOf],
    ['clearAllPlaybackProgress', clearAllPlaybackProgress],
  ] as const)('%s removes nothing once another account signed in', async (_name, helper) => {
    const bucket = await aliceClearStarts();
    const aliceBefore = await storedBuckets('alice');
    signInHere('bob');

    await expect(helper(bucket)).rejects.toBeInstanceOf(AccountChangedError);

    expect(await storedBuckets('alice')).toEqual(aliceBefore);
    await expectBobUntouched();
  });

  it('clearAllPlaybackProgress clears only the resume positions of the account it is given', async () => {
    const bucket = await aliceClearStarts();
    const progressKey = (await bucketKeys('alice')).local[4];

    await clearAllPlaybackProgress(bucket);

    expect(Object.keys(JSON.parse(localStorage.getItem(progressKey) ?? '{}'))).toEqual([]);
    expect(gateway.applied).toEqual([]);
    await expectBobUntouched();
    expect(await storedBuckets(null)).toEqual(signedOutBefore);
  });
});

// Adding or removing one favorite is made for the account signed in when it is asked for.
describe('a single favorite change keeps to its account', () => {
  it('removes a scene favorite of the signed-in account only', async () => {
    await aliceClearStarts();

    await removeFromFavorites('scene-1');

    expect(gateway.core.alice.scenes).toEqual([]);
    expect(appliedAs('alice')).toEqual([
      'DELETE /api/v1/libraries/library/scenes/scene-1/favorite as alice',
    ]);
    await expectBobUntouched();
  });

  it('sends no removal for another account that signs in here after the favorites were read', async () => {
    await aliceClearStarts();
    const held = hold('GET /api/v1/favorites');
    const removing = removeFromFavorites('scene-1');
    await held.arrived;

    signInHere('bob');
    held.release();
    await removing;

    expect(gateway.applied).toEqual([]);
    expect(gateway.core.alice).toEqual(coreOf());
    await expectBobUntouched();
  });

  it('Core refuses the removal once another tab signed in after the last check', async () => {
    await aliceClearStarts();
    const held = hold('DELETE /api/v1/libraries/library/scenes/scene-1/favorite', true);
    const removing = removeFromFavorites('scene-1');
    await held.arrived;

    signInElsewhere('bob');
    held.release();
    await removing;

    expect(gateway.refused).toEqual([
      'DELETE /api/v1/libraries/library/scenes/scene-1/favorite as bob',
    ]);
    expect(gateway.core.alice).toEqual(coreOf());
    await expectBobUntouched();
  });

  it('Core refuses a performer favorite removal once another tab signed in after the last check', async () => {
    await aliceClearStarts();
    const held = hold('DELETE /api/v1/favorites/performers/performer-1', true);
    const removing = removePerformerFromFavorites('performer-1');
    await held.arrived;

    signInElsewhere('bob');
    held.release();
    await removing;

    expect(gateway.refused).toEqual(['DELETE /api/v1/favorites/performers/performer-1 as bob']);
    expect(gateway.core.alice).toEqual(coreOf());
    await expectBobUntouched();
  });

  // Every write names its account now, adds included: Core refuses one sent with another
  // account's cookie (409 account_mismatch) and nothing of that account changes.
  it.each([
    [
      'PUT /api/v1/favorites/performers/performer-2',
      () => addPerformerToFavorites({ id: 'performer-2', name: 'Performer 2' }),
    ],
    [
      'PUT /api/v1/libraries/library/scenes/scene-2/favorite',
      () => addToFavorites({ id: 'scene-2', libraryId: 'library', title: 'Scene 2' }),
    ],
  ] as const)(
    'Core refuses the add %s once another tab signed in after the last check',
    async (step, change) => {
      await aliceClearStarts();
      const held = hold(step, true);
      const changing = change();
      await held.arrived;

      signInElsewhere('bob');
      held.release();
      await changing;

      expect(gateway.refused).toEqual([`${step} as bob`]);
      expect(gateway.adds).toEqual([]);
      expect(gateway.core.alice).toEqual(coreOf());
      await expectBobUntouched();
    }
  );

  // Without Core user data, favorites live in each account's own bucket.
  it.each([
    ['removes', () => removePerformerFromFavorites('performer-1')],
    ['adds', () => addPerformerToFavorites({ id: 'performer-2', name: 'Performer 2' })],
  ] as const)(
    '%s a browser-held favorite in the account it was made for, never the next one',
    async (_name, change) => {
      gateway.userDataAvailable = false;
      await aliceClearStarts();
      const aliceBefore = await storedBuckets('alice');
      const held = hold('GET /auth/user');
      const changing = change();
      await held.arrived;

      signInHere('bob');
      held.release();
      await changing;

      expect(await storedBuckets('alice')).toEqual(aliceBefore);
      await expectBobUntouched();
    }
  );

  // A clear made on another device after this page last learned the category: Core refuses the
  // write (409 user_data_erased), the page adopts the refusal and drops the write. It is not kept
  // in the browser bucket, and the next write is sent under the adopted generation.
  it('drops a favorite write Core refuses for a clear made elsewhere, and adopts it', async () => {
    await aliceClearStarts();
    const favoritesKey = (await bucketKeys('alice')).local[2];
    const bucketBefore = localStorage.getItem(favoritesKey);
    const held = hold('PUT /api/v1/favorites/performers/performer-2');
    const adding = addPerformerToFavorites({ id: 'performer-2', name: 'Performer 2' });
    await held.arrived;

    clearElsewhere('alice', ['entity_favorites.performers']);
    held.release();
    await adding;

    expect(gateway.erasedWrites).toEqual(['PUT /api/v1/favorites/performers/performer-2 as alice']);
    expect(gateway.core.alice.entities.performers).toEqual([]);
    expect(localStorage.getItem(favoritesKey)).toBe(bucketBefore);
    expect(storedGenerations(await digestOf('alice'))?.['entity_favorites.performers']).toBe(1);

    await addPerformerToFavorites({ id: 'performer-2', name: 'Performer 2' });
    expect(gateway.core.alice.entities.performers).toEqual(['performer-2']);
    expect(gateway.erasedWrites).toHaveLength(1);
    await expectBobUntouched();
  });

  // A clear learned from another device drops this page's server copies of the category and
  // keeps device-only data (the account's browser bucket).
  it('drops cached server copies of a category cleared elsewhere and keeps device-only data', async () => {
    await aliceClearStarts();
    const keys = await bucketKeys('alice');
    const deviceOnly = localStorage.getItem(keys.local[2]);
    await readClearGenerations();
    const updates = vi.fn();
    window.addEventListener('favoritesUpdated', updates);

    clearElsewhere('alice', ['scene_favorites']);
    await readClearGenerations();
    await clearGenerationsLearned();

    expect(sessionStorage.getItem(keys.session[1])).toBeNull();
    expect(localStorage.getItem(keys.local[2])).toBe(deviceOnly);
    expect(updates).toHaveBeenCalled();
    window.removeEventListener('favoritesUpdated', updates);
    await expectBobUntouched();
  });

  it('edits only what the account bucket holds when Core holds no user data', async () => {
    gateway.userDataAvailable = false;
    await aliceClearStarts();
    const favoritesKey = (await bucketKeys('alice')).local[2];

    await removePerformerFromFavorites('performer-1');

    expect(JSON.parse(localStorage.getItem(favoritesKey)!).performers).toEqual([
      { id: 'alice', name: 'alice', addedAt: 2 },
    ]);
    await expectBobUntouched();
  });
});
