// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

import { createLogoutReplayGuard } from '../oidc-backchannel-logout.js';
import { RedisClient } from '../redis.js';

// A store with Valkey's semantics for the two operations the guard uses: SET NX EX is one atomic
// step, and compare-and-delete removes a key only while it holds the given value.
const createAtomicStore = () => {
  const values = new Map();
  return {
    isConnected: true,
    values,
    async setIfAbsent(key, value) {
      await Promise.resolve();
      if (values.has(key)) return false;
      values.set(key, value);
      return true;
    },
    async deleteIfEquals(key, value) {
      await Promise.resolve();
      if (values.get(key) !== value) return false;
      values.delete(key);
      return true;
    },
  };
};

describe('logout replay claims shared by gateway instances', () => {
  it('lets exactly one of two concurrent claims of one jti win', async () => {
    const store = createAtomicStore();
    const first = createLogoutReplayGuard({ store });
    const second = createLogoutReplayGuard({ store });
    const results = await Promise.all([first.claim('jti-1'), second.claim('jti-1')]);
    expect(results.filter(Boolean)).toHaveLength(1);
  });

  it('releases only a claim it still owns', async () => {
    const store = createAtomicStore();
    const first = createLogoutReplayGuard({ store });
    const second = createLogoutReplayGuard({ store });
    expect(await first.claim('jti-2')).toBe(true);
    const [key] = store.values.keys();
    // The first claim lapsed and another instance claimed the token meanwhile.
    store.values.set(key, 'another-instance');
    await first.release('jti-2');
    expect(store.values.get(key)).toBe('another-instance');
    // A release by an instance that never claimed deletes nothing either.
    await second.release('jti-2');
    expect(store.values.get(key)).toBe('another-instance');
  });

  it('lets the provider retry after its own release', async () => {
    const store = createAtomicStore();
    const first = createLogoutReplayGuard({ store });
    const second = createLogoutReplayGuard({ store });
    expect(await first.claim('jti-3')).toBe(true);
    await first.release('jti-3');
    expect(await second.claim('jti-3')).toBe(true);
    expect(await first.claim('jti-3')).toBe(false);
  });

  it('refuses the claim when the store fails', async () => {
    const guard = createLogoutReplayGuard({
      store: {
        isConnected: true,
        setIfAbsent: async () => {
          throw new Error('Valkey is unreachable');
        },
      },
    });
    expect(await guard.claim('jti-4')).toBe(false);
  });

  it('lets the retry after a store error reach the store again', async () => {
    const store = createAtomicStore();
    const claimOnStore = store.setIfAbsent;
    let failures = 1;
    store.setIfAbsent = vi.fn(async (...args) => {
      if (failures > 0) {
        failures -= 1;
        throw new Error('Valkey is unreachable');
      }
      return claimOnStore(...args);
    });
    const guard = createLogoutReplayGuard({ store });

    expect(await guard.claim('jti-5')).toBe(false);
    // The same instance, the provider's retry: not mistaken for a replay.
    expect(await guard.claim('jti-5')).toBe(true);
    expect(store.setIfAbsent).toHaveBeenCalledTimes(2);
  });

  it('keeps the local reservation when the token is genuinely claimed elsewhere', async () => {
    const store = createAtomicStore();
    const other = createLogoutReplayGuard({ store });
    expect(await other.claim('jti-6')).toBe(true);
    store.setIfAbsent = vi.fn(store.setIfAbsent);
    const guard = createLogoutReplayGuard({ store });

    expect(await guard.claim('jti-6')).toBe(false);
    expect(await guard.claim('jti-6')).toBe(false);
    // The second refusal came from the local reservation, not the store.
    expect(store.setIfAbsent).toHaveBeenCalledTimes(1);
  });
});

// Against a real Valkey when VELVET_TEST_VALKEY_URL names one (for example a disposable
// container); skipped otherwise.
const valkeyUrl = process.env.VELVET_TEST_VALKEY_URL;
describe.skipIf(!valkeyUrl)('logout replay claims on Valkey', () => {
  const clients = [];
  const connect = async () => {
    const client = new RedisClient();
    client.redis_url = valkeyUrl;
    await client.connect();
    clients.push(client);
    return client;
  };
  let first;
  let second;

  beforeAll(async () => {
    first = await connect();
    second = await connect();
  });

  afterAll(async () => {
    await Promise.all(clients.map((client) => client.client?.quit().catch(() => {})));
  });

  it('lets exactly one of two concurrent claims across two connections win', async () => {
    const jti = `jti-${Date.now()}-${Math.random()}`;
    const guards = [
      createLogoutReplayGuard({ store: first }),
      createLogoutReplayGuard({ store: second }),
    ];
    const results = await Promise.all(guards.map((guard) => guard.claim(jti)));
    expect(results.filter(Boolean)).toHaveLength(1);
  });

  it('compare-and-deletes: a stale owner never frees the current claim', async () => {
    const key = `velvet:test:claim:${Date.now()}-${Math.random()}`;
    expect(await first.setIfAbsent(key, 'owner-a', 60)).toBe(true);
    expect(await second.setIfAbsent(key, 'owner-b', 60)).toBe(false);
    expect(await second.deleteIfEquals(key, 'owner-b')).toBe(false);
    expect(await first.client.get(key)).toBe('owner-a');
    expect(await first.deleteIfEquals(key, 'owner-a')).toBe(true);
    expect(await first.client.get(key)).toBeNull();
    expect(await second.setIfAbsent(key, 'owner-b', 60)).toBe(true);
    await first.client.del(key);
  });
});
