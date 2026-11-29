import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// The two clears outside DELETE /api/v1/user-data, a recommendation-feedback reset and a
// release-following erase, name the account they are made for (expectedAccount) and are sent only
// while it is still the current one here. So do the ordinary writes beside them
// (feedback and follows). A fake Core acts for the account its session
// cookie names when a request reaches it, and refuses one naming another account (409
// account_mismatch) before the user-data plugin changes anything.

const accounts = {
  alice: { id: 'alice', sub: 'alice', issuer: 'https://auth.test', accountPin: 'a'.repeat(64) },
  bob: { id: 'bob', sub: 'bob', issuer: 'https://auth.test', accountPin: 'b'.repeat(64) },
};
type Name = keyof typeof accounts;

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
];

let cookie: Name;
let switchOnArrival: Name | null;
let mutations: string[];
let refused: string[];
let sent: number;
let storageLookup: Promise<void> | null;

const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const request =
    input instanceof Request ? input : new Request(new URL(String(input), location.origin), init);
  const url = new URL(request.url);
  sent++;
  // Another tab signs another account in just before this request reaches Core.
  if (switchOnArrival && url.pathname.startsWith('/api/v1/account/')) cookie = switchOnArrival;
  const user = accounts[cookie];
  const headers = {
    'Velvet-Account': user.accountPin,
    'Velvet-Clear-Generations': 'recommendation_feedback=1, release_following=1',
  };
  const expected = url.searchParams.get('expectedAccount');
  if (expected !== null && expected !== user.accountPin) {
    refused.push(`${request.method} ${url.pathname} as ${cookie}`);
    return Response.json(
      { error: { code: 'account_mismatch', message: 'Another account.' } },
      { status: 409 }
    );
  }
  if (url.pathname === '/auth/user') return Response.json({ authenticated: true, user });
  if (url.pathname === '/api/v1/system/info') {
    await storageLookup;
    return Response.json({ userData: { available: true, enabled: true } });
  }
  if (request.method === 'GET' && url.pathname === '/api/v1/user-data') {
    const clearGenerations = Object.fromEntries(categories.map((category) => [category, 1]));
    return Response.json({ clearGenerations }, { headers });
  }
  if (request.method === 'PUT' && url.pathname === '/api/v1/account/recommendation-feedback') {
    const { action } = (await request.json()) as { action: string };
    mutations.push(`${action} as ${cookie} naming ${expected}`);
    return Response.json({ items: [] }, { headers });
  }
  if (request.method === 'PUT' && url.pathname === '/api/v1/account/release-following') {
    const { operation } = (await request.json()) as { operation: string };
    mutations.push(`${operation} as ${cookie} naming ${expected}`);
    return Response.json({ follows: [], items: [] }, { headers });
  }
  throw new Error(`Unexpected ${request.method} ${url.pathname}`);
};

const load = async () => ({
  sync: await import('../../../modules/user-data/accountSync'),
  feedback: await import('../recommendationFeedbackSdk'),
  releases: await import('../releaseFollowingSdk'),
  client: (await import('../generated/client.gen')).client,
});
let page: Awaited<ReturnType<typeof load>>;

const subjectOf = (name: Name) => `oidc\0${accounts[name].issuer}\0${accounts[name].sub}`;
const clears = [
  [
    'a recommendation-feedback reset',
    () => page.feedback.writeCoreRecommendationFeedback({ action: 'reset' }),
    'PUT /api/v1/account/recommendation-feedback',
    'reset',
  ],
  [
    'a release-following erase',
    () => page.releases.writeCoreReleaseFollowing({ operation: 'erase' }),
    'PUT /api/v1/account/release-following',
    'erase',
  ],
  [
    'a recommendation-feedback write',
    () =>
      page.feedback.writeCoreRecommendationFeedback({
        action: 'more',
        kind: 'performer',
        id: 'performer-1',
        libraryId: 'library-1',
      }),
    'PUT /api/v1/account/recommendation-feedback',
    'more',
  ],
  [
    'a release follow',
    () =>
      page.releases.writeCoreReleaseFollowing({
        operation: 'follow',
        follow: { libraryId: 'library-1', performerId: 'performer-1', sourceActorId: 'actor-1' },
      }),
    'PUT /api/v1/account/release-following',
    'follow',
  ],
] as const;

beforeEach(async () => {
  vi.resetModules();
  vi.stubGlobal('crypto', webcrypto);
  localStorage.clear();
  cookie = 'alice';
  switchOnArrival = null;
  mutations = [];
  refused = [];
  sent = 0;
  storageLookup = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  page = await load();
  page.sync.observeOfflineAccount(subjectOf('alice'), accounts.alice.accountPin);
});

afterEach(() => {
  page.sync.retireOfflineAccount();
  vi.unstubAllGlobals();
});

describe.each(clears)('%s', (_name, clear, step, verb) => {
  it('names the signed-in account to Core', async () => {
    await clear();
    expect(mutations).toEqual([`${verb} as alice naming ${accounts.alice.accountPin}`]);
    expect(refused).toEqual([]);
  });

  it('is refused for another account whose cookie reaches Core with it, and changes nothing', async () => {
    const checks = vi.fn();
    window.addEventListener('velvet-account-check', checks);
    switchOnArrival = 'bob';

    await expect(clear()).rejects.toBeInstanceOf(page.sync.AccountChangedError);

    expect(refused).toEqual([`${step} as bob`]);
    expect(mutations).toEqual([]);
    // The refusal is an account change: the tab checks its session.
    expect(checks).toHaveBeenCalled();
    window.removeEventListener('velvet-account-check', checks);
  });

  it('is not sent once another account signed in here before it reached fetch', async () => {
    const clearing = clear();
    // This tab learns of Bob before the request is handed to fetch.
    page.sync.observeOfflineAccount(subjectOf('bob'), accounts.bob.accountPin);

    await expect(clearing).rejects.toBeInstanceOf(page.sync.AccountChangedError);
    expect(sent).toBe(0);
    expect(mutations).toEqual([]);
  });

  // The fetch-time guard: the account is checked again in the step that hands the request to fetch.
  it('is not sent once another account signed in here while the request was being built', async () => {
    const switchWhileBuilding = page.client.interceptors.request.use((request) => {
      page.sync.observeOfflineAccount(subjectOf('bob'), accounts.bob.accountPin);
      return request;
    });

    await expect(clear()).rejects.toBeInstanceOf(page.sync.AccountChangedError);
    page.client.interceptors.request.eject(switchWhileBuilding);
    expect(sent).toBe(0);
    expect(mutations).toEqual([]);
  });
});

it.each([
  [
    'feedback',
    async () =>
      (
        await import('../../../modules/user-data/recommendationFeedback')
      ).updateRecommendationFeedback({ action: 'reset' }),
  ],
  [
    'release following',
    async () =>
      (await import('../../../modules/user-data/releaseFollowing')).updateReleaseFollowing({
        operation: 'erase',
      }),
  ],
] as const)(
  'drops a %s change if the tab switches accounts during storage resolution',
  async (_kind, change) => {
    const gate = Promise.withResolvers<void>();
    storageLookup = gate.promise;
    const result = change().catch((error: unknown) => error);
    await vi.waitFor(() =>
      expect(
        vi
          .mocked(fetch)
          .mock.calls.some(
            ([input]) =>
              input instanceof Request && new URL(input.url).pathname === '/api/v1/system/info'
          )
      ).toBe(true)
    );
    page.sync.observeOfflineAccount(subjectOf('bob'), accounts.bob.accountPin);
    switchOnArrival = 'bob';
    gate.resolve();

    const error = await result;
    expect(mutations).toEqual([]);
    expect(error).toMatchObject({ name: 'AccountChangedError' });
    expect(refused).toEqual([]);
  }
);
