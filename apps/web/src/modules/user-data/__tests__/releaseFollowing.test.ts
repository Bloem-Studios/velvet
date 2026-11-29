import React from 'react';
import { QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, waitFor } from '@testing-library/react';
import ReleaseFollowingPoller from '../../../components/ReleaseFollowingPoller';
import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { queryKeys } from '../../../platform/query/keys';
import { queryClient } from '../../../platform/query/client';
import { getAuthenticatedSessionUser } from '../../../platform/query/sessionAuthQueryOptions';
import {
  readReleaseFollowing,
  updateReleaseFollowing,
  checkBrowserReleaseFollowing,
  clearBrowserReleaseFollowing,
  exportReleaseFollowing,
} from '../releaseFollowing';
import { resetUserDataHome } from '../userDataHome';
import { resolveCurrentAccountBucket } from '../accountBuckets';
import { observeOfflineAccount, retireOfflineAccount } from '../accountSync';
import { accountSubject } from '../../../platform/query/accountSubject';

// This tab signs in as an account, and the bucket a clear of it captures.
const bucketSignedInAs = (account: string) => {
  observeOfflineAccount(accountSubject({ id: account, sub: account, issuer: 'https://auth.test' }));
  return resolveCurrentAccountBucket();
};

beforeEach(async () => {
  localStorage.clear();
  queryClient.clear();
  resetUserDataHome();
  observeOfflineAccount(accountSubject({ id: 'alice', sub: 'alice', issuer: 'https://auth.test' }));
  vi.stubGlobal('crypto', webcrypto);
});
vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: null }),
}));

afterEach(() => {
  retireOfflineAccount();
  cleanup();
  queryClient.clear();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});
it('keeps follows separate from favorites, discovers stable IDs, and retains choices across checks', async () => {
  let account = 'alice';
  let enabled = true;
  let sceneId: string | undefined = undefined;
  let sourceCalls = 0;
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user')
      return Response.json({
        authenticated: true,
        user: { id: account, sub: account, issuer: 'https://auth.test' },
      });
    if (url.pathname === '/api/v1/system/info')
      return Response.json({ userData: { available: false, enabled } });
    if (url.pathname.startsWith('/api/v1/release-sources/')) {
      sourceCalls++;
      return Response.json({
        outcome: 'ok',
        items: [
          {
            externalId: 'Video1',
            code: 'ABC-001',
            title: 'A release',
            date: '2026-10-06',
            sceneId,
          },
        ],
      });
    }
    throw new Error('Unexpected request ' + url.pathname);
  });
  await updateReleaseFollowing(
    {
      operation: 'follow',
      follow: { libraryId: 'library-a', performerId: 'performer-a', sourceActorId: 'ActorA' },
    },
    'Alice'
  );
  await checkBrowserReleaseFollowing();
  let data = await readReleaseFollowing();
  expect(data.home).toBe('browser');
  expect(data.follows[0].status).toBe('ok');
  expect(data.items).toHaveLength(1);
  expect(localStorage.getItem('favorites')).toBeNull();
  await updateReleaseFollowing({ operation: 'state', externalId: 'Video1', state: 'wanted' });
  data = await readReleaseFollowing();
  expect(data.items[0].state).toBe('wanted');
  sceneId = 'local-scene';
  vi.setSystemTime(Date.now() + 7 * 3600_000);
  await checkBrowserReleaseFollowing();
  expect((await readReleaseFollowing()).items[0]).toMatchObject({
    sceneId: 'local-scene',
    state: 'wanted',
  });
  enabled = false;
  // Disable immediately after an enabled capability was cached, with a due follow.
  await updateReleaseFollowing(
    {
      operation: 'follow',
      follow: {
        libraryId: 'library-a',
        performerId: 'performer-disabled',
        sourceActorId: 'ActorDisabled',
      },
    },
    'Disabled follow'
  );
  const callsBeforeDisable = sourceCalls;
  const beforeDisable = await readReleaseFollowing();
  await checkBrowserReleaseFollowing();
  expect(sourceCalls).toBe(callsBeforeDisable);
  expect(await readReleaseFollowing()).toEqual(beforeDisable);
  account = 'bob';
  queryClient.removeQueries({ queryKey: queryKeys.session() });
  expect((await readReleaseFollowing()).follows).toEqual([]);
  account = 'alice';
  queryClient.removeQueries({ queryKey: queryKeys.session() });
  expect((await readReleaseFollowing()).follows[0].performerId).toBe('performer-a');
  await updateReleaseFollowing({ operation: 'unfollow', followId: 'performer-a' });
  expect((await readReleaseFollowing()).items[0].state).toBe('wanted');
  clearBrowserReleaseFollowing(await bucketSignedInAs('alice'));
  expect((await readReleaseFollowing()).items).toEqual([]);
});

it('keeps server storage authoritative when the release resource needs an upgrade', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user')
      return Response.json({
        authenticated: true,
        user: { id: 'alice', sub: 'alice', issuer: 'https://auth.test' },
      });
    if (url.pathname === '/api/v1/system/info')
      return Response.json({ userData: { available: true, enabled: true } });
    return Response.json(
      {
        error: {
          code: 'release_following_unavailable',
          message: 'Update Velvet User Data in Plugins.',
        },
      },
      { status: 503 }
    );
  });
  await expect(readReleaseFollowing()).rejects.toThrow('Update Velvet User Data');
  expect(
    Object.keys(localStorage).some((key) => key.startsWith('velvet.userData.releaseFollowing'))
  ).toBe(false);
});

it('limits the first successful check for each follow to twenty releases', async () => {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user')
      return Response.json({
        authenticated: true,
        user: { id: 'alice', sub: 'alice', issuer: 'https://auth.test' },
      });
    if (url.pathname === '/api/v1/system/info')
      return Response.json({ userData: { available: false, enabled: true } });
    const actor = url.pathname.split('/').at(-1);
    return Response.json({
      outcome: 'ok',
      items: Array.from({ length: 50 }, (_, i) => ({
        externalId: `${actor}Video${i}`,
        code: 'ABC-001',
        title: 'Release',
        date: '2026-10-06',
      })),
    });
  });
  for (const id of ['one', 'two']) {
    await updateReleaseFollowing(
      { operation: 'follow', follow: { libraryId: 'library', performerId: id, sourceActorId: id } },
      id
    );
    await checkBrowserReleaseFollowing();
  }
  expect((await readReleaseFollowing()).items).toHaveLength(40);
});

it('resumes automatic checks after a temporary activation read failure', async () => {
  let unavailable = false;
  let statusCalls = 0;
  let sourceCalls = 0;
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user')
      return Response.json({
        authenticated: true,
        user: { id: 'alice', sub: 'alice', issuer: 'https://auth.test' },
      });
    if (url.pathname === '/api/v1/system/info') {
      statusCalls++;
      if (unavailable) throw new Error('Temporary network failure');
      return Response.json({ userData: { available: false, enabled: true } });
    }
    sourceCalls++;
    return Response.json({ outcome: 'ok', items: [] });
  });
  await updateReleaseFollowing(
    {
      operation: 'follow',
      follow: { libraryId: 'library', performerId: 'performer', sourceActorId: 'ActorA' },
    },
    'Alice'
  );
  unavailable = true;
  const before = statusCalls;
  await act(async () => {
    render(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(ReleaseFollowingPoller)
      )
    );
  });
  await waitFor(() => expect(statusCalls).toBeGreaterThan(before));
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expect(sourceCalls).toBe(0);
  unavailable = false;
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await waitFor(() => expect(sourceCalls).toBe(1));
});

// These regressions cross the release owner and generated transport, including the real
// session/status caches. A status response can be deferred independently of source work.
const deferred = <T>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
};

const releaseSession = () => {
  const state = {
    account: 'alice',
    available: false,
    enabled: true,
    statusFailure: false,
    sessionFailure: null as 'http' | 'network' | 'json' | null,
    sessionBody: undefined as unknown,
    sessionGate: null as ReturnType<typeof deferred<void>> | null,
    statusGate: null as ReturnType<typeof deferred<void>> | null,
    sourceGate: null as ReturnType<typeof deferred<void>> | null,
    coreGate: null as ReturnType<typeof deferred<void>> | null,
    statusStarted: vi.fn(),
    sourceStarted: vi.fn(),
    coreReads: vi.fn(),
    sessionStarted: vi.fn(),
  };
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
    if (url.pathname === '/auth/user') {
      state.sessionStarted();
      const body = state.sessionBody ?? {
        authenticated: true,
        user: { id: state.account, sub: state.account, issuer: 'https://auth.test' },
      };
      const gate = state.sessionGate;
      state.sessionGate = null;
      if (gate) await gate.promise;
      if (state.sessionFailure === 'network') throw new Error('Session unavailable');
      if (state.sessionFailure === 'http') return new Response('', { status: 503 });
      if (state.sessionFailure === 'json') return new Response('invalid JSON');
      return Response.json(body);
    }
    if (url.pathname === '/api/v1/system/info') {
      state.statusStarted();
      const gate = state.statusGate;
      state.statusGate = null;
      if (gate) await gate.promise;
      if (state.statusFailure) throw new Error('Temporary status failure');
      return Response.json({ userData: { available: state.available, enabled: state.enabled } });
    }
    if (url.pathname.startsWith('/api/v1/release-sources/')) {
      state.sourceStarted(url.pathname.split('/').at(-1));
      if (state.sourceGate) await state.sourceGate.promise;
      return Response.json({
        outcome: 'ok',
        items: [{ externalId: 'Video1', code: 'ABC-001', title: 'Release', date: '2026-10-06' }],
      });
    }
    if (url.pathname === '/api/v1/account/release-following') {
      state.coreReads();
      if (state.coreGate) await state.coreGate.promise;
      return Response.json({ follows: [], items: [], choices: {} });
    }
    throw new Error('Unexpected request ' + url.pathname);
  });
  const switchAccount = (account: string) => {
    state.account = account;
  };
  const follow = (id = 'performer') =>
    updateReleaseFollowing(
      {
        operation: 'follow',
        follow: { libraryId: 'library', performerId: id, sourceActorId: 'ActorA' },
      },
      id
    );
  const stored = () =>
    Array.from({ length: localStorage.length }, (_, index) => {
      const key = localStorage.key(index)!;
      return [key, localStorage.getItem(key)];
    });
  return { state, switchAccount, follow, stored };
};

it('exports the current account after cookies change without a session-cache reset, and clears only the account it is given', async () => {
  const { follow, switchAccount } = releaseSession();
  await follow('alice-private-follow');
  await updateReleaseFollowing({ operation: 'state', externalId: 'AliceVideo', state: 'wanted' });
  // The retained tab still has Alice's fresh UI query when another tab signs in as Bob.
  await getAuthenticatedSessionUser();
  switchAccount('bob');
  expect(await exportReleaseFollowing()).toMatchObject({ follows: [], items: [], choices: {} });
  await bucketSignedInAs('bob');
  await follow('bob-follow');
  clearBrowserReleaseFollowing(await bucketSignedInAs('bob'));
  switchAccount('alice');
  expect(await exportReleaseFollowing()).toMatchObject({
    follows: [expect.objectContaining({ performerId: 'alice-private-follow' })],
    choices: { AliceVideo: 'wanted' },
  });
});

it('does not reuse an older pending UI session request for a private export', async () => {
  const { state, follow, switchAccount } = releaseSession();
  await follow('alice-private-follow');
  const gate = deferred<void>();
  state.sessionGate = gate;
  // Arrange an in-flight UI request; keep its result cached across the later cookie switch.
  queryClient.removeQueries({ queryKey: queryKeys.session() });
  const before = state.sessionStarted.mock.calls.length;
  const oldSession = getAuthenticatedSessionUser();
  await waitFor(() => expect(state.sessionStarted.mock.calls.length).toBeGreaterThan(before));
  switchAccount('bob');
  const exported = exportReleaseFollowing();
  gate.resolve();
  await oldSession;
  expect(await exported).toMatchObject({ follows: [], items: [], choices: {} });
});

it.each(['http', 'network', 'json', 'malformed', 'missing account'] as const)(
  'does not export or check either browser bucket when the session lookup fails: %s',
  async (failure) => {
    const { state, follow, stored } = releaseSession();
    await follow('alice-private-follow');
    await getAuthenticatedSessionUser();
    localStorage.setItem(
      'velvet.userData.releaseFollowing.v1',
      JSON.stringify({ follows: [], items: [], choices: { AnonymousVideo: 'wanted' } })
    );
    const before = stored();
    if (failure === 'malformed') state.sessionBody = {};
    else if (failure === 'missing account') state.sessionBody = { authenticated: true, user: {} };
    else state.sessionFailure = failure;
    await expect(exportReleaseFollowing()).rejects.toThrow();
    await checkBrowserReleaseFollowing();
    expect(state.sourceStarted).not.toHaveBeenCalled();
    expect(stored()).toEqual(before);
  }
);

it.each([
  { authenticated: false, user: null },
  { authenticated: true, user: { id: 'dev-user', authDisabled: true } },
])('preserves explicitly signed-out and development browser storage: %j', async (body) => {
  const { state, follow } = releaseSession();
  await follow('alice-private-follow');
  await getAuthenticatedSessionUser();
  state.sessionBody = body;
  expect(await exportReleaseFollowing()).toMatchObject({ home: 'browser', follows: [] });
  observeOfflineAccount(null);
  await follow('anonymous-follow');
  expect((await exportReleaseFollowing()).follows[0].performerId).toBe('anonymous-follow');
  state.sessionBody = undefined;
  expect((await exportReleaseFollowing()).follows[0].performerId).toBe('alice-private-follow');
});

it('reads and exports from the current storage authority despite cached browser capability', async () => {
  const { state, follow } = releaseSession();
  await follow();
  await updateReleaseFollowing({ operation: 'state', externalId: 'Video1', state: 'wanted' });
  state.available = true;
  const exported = await exportReleaseFollowing();
  expect(exported).toMatchObject({ home: 'core', follows: [], items: [] });
  expect(exported).not.toHaveProperty('choices.Video1');
  expect(state.coreReads).toHaveBeenCalled();
  state.available = false;
  expect((await readReleaseFollowing()).follows[0].performerId).toBe('performer');
});

it('fails a fresh export closed on a status outage and recovers on an independent retry', async () => {
  const { state, follow } = releaseSession();
  await follow();
  state.statusFailure = true;
  await expect(exportReleaseFollowing()).rejects.toThrow();
  expect(state.coreReads).not.toHaveBeenCalled();
  state.statusFailure = false;
  expect((await exportReleaseFollowing()).follows[0].performerId).toBe('performer');
});

it('does not transfer a scheduled check to a different account while activation is deferred', async () => {
  const { state, switchAccount, follow, stored } = releaseSession();
  await follow('alice-follow');
  switchAccount('bob');
  await bucketSignedInAs('bob');
  await follow('bob-follow');
  switchAccount('alice');
  await bucketSignedInAs('alice');
  const before = stored();
  const gate = deferred<void>();
  state.statusGate = gate;
  const calls = state.statusStarted.mock.calls.length;
  const check = checkBrowserReleaseFollowing();
  await waitFor(() => expect(state.statusStarted.mock.calls.length).toBeGreaterThan(calls));
  switchAccount('bob');
  gate.resolve();
  await check;
  expect(state.sourceStarted).not.toHaveBeenCalled();
  expect(stored()).toEqual(before);
});

it('uses one fresh authority decision when server storage is enabled before a due check', async () => {
  const { state, follow, stored } = releaseSession();
  await follow();
  const before = stored();
  state.available = true;
  await checkBrowserReleaseFollowing();
  expect(state.sourceStarted).not.toHaveBeenCalled();
  expect(stored()).toEqual(before);
});

it.each(['account', 'disabled', 'server storage', 'session unavailable'] as const)(
  'discards a deferred source completion after a change in %s',
  async (transition) => {
    const { state, switchAccount, follow, stored } = releaseSession();
    await follow();
    const gate = deferred<void>();
    state.sourceGate = gate;
    const check = checkBrowserReleaseFollowing();
    await waitFor(() => expect(state.sourceStarted).toHaveBeenCalledTimes(1));
    // The lease is already persisted; completion must leave it and all other data alone.
    const leased = stored();
    if (transition === 'account') switchAccount('bob');
    if (transition === 'disabled') state.enabled = false;
    if (transition === 'server storage') state.available = true;
    if (transition === 'session unavailable') state.sessionFailure = 'network';
    gate.resolve();
    await check;
    expect(stored()).toEqual(leased);
  }
);

it('rechecks account identity after the deferred completion activation read', async () => {
  const { state, switchAccount, follow, stored } = releaseSession();
  await follow();
  const source = deferred<void>();
  state.sourceGate = source;
  const check = checkBrowserReleaseFollowing();
  await waitFor(() => expect(state.sourceStarted).toHaveBeenCalledTimes(1));
  const leased = stored();
  const status = deferred<void>();
  state.statusGate = status;
  const calls = state.statusStarted.mock.calls.length;
  source.resolve();
  await waitFor(() => expect(state.statusStarted.mock.calls.length).toBeGreaterThan(calls));
  switchAccount('bob');
  status.resolve();
  await check;
  expect(stored()).toEqual(leased);
});

it('admits only one check while activation and a source request are pending', async () => {
  const { state, follow } = releaseSession();
  await follow('first');
  await follow('second');
  const gate = deferred<void>();
  state.statusGate = gate;
  const calls = state.statusStarted.mock.calls.length;
  const first = checkBrowserReleaseFollowing();
  const second = checkBrowserReleaseFollowing();
  await waitFor(() => expect(state.statusStarted.mock.calls.length).toBeGreaterThan(calls));
  gate.resolve();
  await Promise.all([first, second]);
  expect(state.sourceStarted).toHaveBeenCalledTimes(1);
});

it('rejects a deferred server export after the account changes', async () => {
  const { state, switchAccount } = releaseSession();
  state.available = true;
  const gate = deferred<void>();
  state.coreGate = gate;
  const exported = exportReleaseFollowing();
  // Install the rejection observer before releasing the response.
  const rejected = expect(exported).rejects.toMatchObject({ code: 'user_data_context_changed' });
  await waitFor(() => expect(state.coreReads).toHaveBeenCalledTimes(1));
  switchAccount('bob');
  gate.resolve();
  await rejected;
});

it.each(['unfollow', 'replace'] as const)(
  'keeps a new follow decision when an older leased request completes after %s',
  async (operation) => {
    const { state, follow, stored } = releaseSession();
    await follow();
    const gate = deferred<void>();
    state.sourceGate = gate;
    const check = checkBrowserReleaseFollowing();
    await waitFor(() => expect(state.sourceStarted).toHaveBeenCalledTimes(1));
    if (operation === 'unfollow')
      await updateReleaseFollowing({ operation: 'unfollow', followId: 'performer' });
    else
      await updateReleaseFollowing({
        operation: 'follow',
        follow: { libraryId: 'library', performerId: 'performer', sourceActorId: 'ActorB' },
      });
    const decision = stored();
    gate.resolve();
    await check;
    expect(stored()).toEqual(decision);
    expect((await readReleaseFollowing()).items).toEqual([]);
  }
);
