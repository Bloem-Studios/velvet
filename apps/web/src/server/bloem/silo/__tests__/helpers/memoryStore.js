// Shared test doubles for the Silo façade: a fake clock and an in-memory store with the
// src/server/redis.js semantics the token store relies on.

export function fakeClock(start = 1_800_000_000_000) {
  let t = start;
  return {
    now: () => t,
    advance: (seconds) => {
      t += seconds * 1000;
    },
  };
}

// Mirrors src/server/redis.js: get/set JSON-(de)serialize, setIfAbsent/deleteIfEquals work on the
// raw string (SET NX EX / WATCH-compare-DEL). TTLs run on the fake clock.
export function fakeStore(clock) {
  const data = new Map();
  const live = (key) => {
    const entry = data.get(key);
    if (!entry) return null;
    if (entry.expiresAt !== null && entry.expiresAt <= clock.now()) {
      data.delete(key);
      return null;
    }
    return entry;
  };
  const put = (key, raw, ttl) =>
    data.set(key, { raw, expiresAt: ttl > 0 ? clock.now() + ttl * 1000 : null });
  return {
    data,
    rawValues: () => [...data.entries()].map(([key, entry]) => [key, entry.raw]),
    async get(key) {
      const entry = live(key);
      if (!entry) return null;
      try {
        return JSON.parse(entry.raw);
      } catch {
        return null;
      }
    },
    // redis.js getStrict: throws while the store is down (`store.down = true`), else as get.
    down: false,
    async getStrict(key) {
      if (this.down) throw new Error('Redis is not connected');
      return this.get(key);
    },
    async set(key, value, ttl = 3600) {
      put(key, JSON.stringify(value), ttl);
      return true;
    },
    async del(key) {
      data.delete(key);
      return true;
    },
    async setIfAbsent(key, value, ttlSeconds) {
      if (live(key)) return false;
      put(key, String(value), Math.max(1, Math.floor(ttlSeconds)));
      return true;
    },
    async deleteIfEquals(key, value) {
      const entry = live(key);
      if (!entry || entry.raw !== String(value)) return false;
      data.delete(key);
      return true;
    },
  };
}
