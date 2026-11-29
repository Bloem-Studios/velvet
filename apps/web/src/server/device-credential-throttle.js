/**
 * Failure throttle for device credentials presented on any route.
 *
 * Login routes already carry express-rate-limit, but header credentials (X-Emby-Token,
 * MediaBrowser Authorization, X-DeoVR-Token, DeoVR `?token=`) reach every protected route.
 * Device Identity records each rejected credential here. Three counters apply:
 *
 * - per client IP (any username): a client spraying credentials is refused;
 * - per client, i.e. username + IP: a client failing for one username is refused, while the
 *   same user's devices on other addresses keep working;
 * - per username, only once failures come from many client IPs: a distributed attack on one
 *   username. This limit never refuses a valid credential: callers still validate the
 *   credential and only answer "throttled" when it is wrong (`scope: 'username'`).
 *
 * Only rejected credentials count; successes and missing credentials never do.
 *
 * Memory is bounded: entries live in an insertion-ordered Map used as an LRU, and the oldest
 * entry is evicted once `maxEntries` keys are tracked. Each username entry remembers at most
 * `minDistinctIpsPerUsername` client addresses.
 */

export const DEFAULT_DEVICE_CREDENTIAL_THROTTLE = Object.freeze({
  windowMs: 15 * 60 * 1000,
  maxFailuresPerIp: 20,
  maxFailuresPerClient: 10,
  maxFailuresPerUsername: 50,
  // The username-wide limit applies only when failures come from at least this many client IPs.
  minDistinctIpsPerUsername: 5,
  maxEntries: 10_000,
});

const normalizedUsername = (username) =>
  typeof username === 'string' && username.trim() ? username.trim().toLowerCase() : null;
const normalizedIp = (ip) => ip || 'unknown';

export function createDeviceCredentialThrottle(options = {}) {
  const {
    windowMs,
    maxFailuresPerIp,
    maxFailuresPerClient,
    maxFailuresPerUsername,
    minDistinctIpsPerUsername,
    maxEntries,
    now = Date.now,
  } = { ...DEFAULT_DEVICE_CREDENTIAL_THROTTLE, ...options };
  const entries = new Map();

  const readLive = (key) => {
    const entry = entries.get(key);
    if (!entry) return null;
    if (now() - entry.windowStart >= windowMs) {
      entries.delete(key);
      return null;
    }
    return entry;
  };

  const keysFor = ({ ip, username }) => {
    const address = normalizedIp(ip);
    const user = normalizedUsername(username);
    const keys = [{ key: `ip:${address}`, scope: 'client', limit: maxFailuresPerIp }];
    if (user) {
      keys.push({
        key: `client:${user}\u0000${address}`,
        scope: 'client',
        limit: maxFailuresPerClient,
      });
      keys.push({ key: `user:${user}`, scope: 'username', limit: maxFailuresPerUsername });
    }
    return keys;
  };

  const isOverLimit = ({ scope, limit }, entry) =>
    entry.failures >= limit &&
    (scope !== 'username' || entry.ips.size >= minDistinctIpsPerUsername);

  return {
    /**
     * `{ blocked: false }` or `{ blocked: true, scope, retryAfterSeconds }`. `scope: 'client'`
     * refuses this client outright; `scope: 'username'` means the username is under a
     * distributed attack and only wrong credentials should be refused.
     */
    check(subject) {
      let clientRetryMs = 0;
      let usernameRetryMs = 0;
      for (const counter of keysFor(subject)) {
        const entry = readLive(counter.key);
        if (!entry || !isOverLimit(counter, entry)) continue;
        const retryMs = entry.windowStart + windowMs - now();
        if (counter.scope === 'client') clientRetryMs = Math.max(clientRetryMs, retryMs);
        else usernameRetryMs = Math.max(usernameRetryMs, retryMs);
      }
      const retryAfter = (ms) => Math.max(1, Math.ceil(ms / 1000));
      if (clientRetryMs > 0) {
        return { blocked: true, scope: 'client', retryAfterSeconds: retryAfter(clientRetryMs) };
      }
      if (usernameRetryMs > 0) {
        return { blocked: true, scope: 'username', retryAfterSeconds: retryAfter(usernameRetryMs) };
      }
      return { blocked: false };
    },

    recordFailure(subject) {
      const address = normalizedIp(subject?.ip);
      for (const { key, scope } of keysFor(subject ?? {})) {
        const entry = readLive(key) || { failures: 0, windowStart: now(), ips: new Set() };
        entry.failures += 1;
        if (scope === 'username' && entry.ips.size < minDistinctIpsPerUsername) {
          entry.ips.add(address);
        }
        // Re-insert so the Map's insertion order tracks recency.
        entries.delete(key);
        entries.set(key, entry);
        while (entries.size > maxEntries) {
          entries.delete(entries.keys().next().value);
        }
      }
    },

    get size() {
      return entries.size;
    },
  };
}
