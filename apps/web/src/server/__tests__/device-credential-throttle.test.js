import { describe, expect, it } from 'vitest';

import { createDeviceCredentialThrottle } from '../device-credential-throttle.js';

const createClock = (start = 1_000_000) => {
  let current = start;
  return { now: () => current, advance: (ms) => (current += ms) };
};

describe('createDeviceCredentialThrottle', () => {
  it('blocks a client IP after N failures within the window and reports Retry-After', () => {
    const clock = createClock();
    const throttle = createDeviceCredentialThrottle({
      windowMs: 60_000,
      maxFailuresPerIp: 3,
      maxFailuresPerUsername: 100,
      now: clock.now,
    });

    for (let attempt = 0; attempt < 3; attempt += 1) {
      expect(throttle.check({ ip: '203.0.113.9', username: `user${attempt}` })).toEqual({
        blocked: false,
      });
      throttle.recordFailure({ ip: '203.0.113.9', username: `user${attempt}` });
    }

    clock.advance(20_000);
    expect(throttle.check({ ip: '203.0.113.9', username: 'someone-else' })).toEqual({
      blocked: true,
      scope: 'client',
      retryAfterSeconds: 40,
    });
    expect(throttle.check({ ip: '198.51.100.1', username: 'someone-else' }).blocked).toBe(false);

    clock.advance(40_000);
    expect(throttle.check({ ip: '203.0.113.9', username: 'someone-else' }).blocked).toBe(false);
  });

  it('throttles only the failing client when one client keeps failing for a username', () => {
    const throttle = createDeviceCredentialThrottle({
      maxFailuresPerIp: 100,
      maxFailuresPerClient: 3,
      maxFailuresPerUsername: 3,
      minDistinctIpsPerUsername: 3,
    });

    for (let attempt = 0; attempt < 10; attempt += 1) {
      throttle.recordFailure({ ip: '203.0.113.66', username: 'Viewer' });
    }

    expect(throttle.check({ ip: '203.0.113.66', username: 'viewer' })).toMatchObject({
      blocked: true,
      scope: 'client',
    });
    // The user's own devices elsewhere are not locked out by someone who knows the username.
    expect(throttle.check({ ip: '198.51.100.7', username: 'viewer' })).toEqual({ blocked: false });
  });

  it('applies the username-wide limit only when failures come from many client IPs', () => {
    const throttle = createDeviceCredentialThrottle({
      maxFailuresPerIp: 100,
      maxFailuresPerClient: 100,
      maxFailuresPerUsername: 4,
      minDistinctIpsPerUsername: 3,
    });

    throttle.recordFailure({ ip: '203.0.113.1', username: 'Viewer' });
    throttle.recordFailure({ ip: '203.0.113.1', username: 'viewer' });
    throttle.recordFailure({ ip: '203.0.113.2', username: 'viewer' });
    throttle.recordFailure({ ip: '203.0.113.2', username: 'viewer' });
    expect(throttle.check({ ip: '203.0.113.9', username: 'viewer' }).blocked).toBe(false);

    throttle.recordFailure({ ip: '203.0.113.3', username: 'VIEWER' });
    expect(throttle.check({ ip: '203.0.113.9', username: 'viewer' })).toMatchObject({
      blocked: true,
      scope: 'username',
    });
    expect(throttle.check({ ip: '203.0.113.9', username: 'other' }).blocked).toBe(false);
  });

  it('keeps memory bounded by evicting the least recently failed keys', () => {
    const throttle = createDeviceCredentialThrottle({
      maxFailuresPerIp: 1,
      maxFailuresPerUsername: 1,
      maxEntries: 4,
    });

    throttle.recordFailure({ ip: 'first', username: 'first' });
    for (let index = 0; index < 10; index += 1) {
      throttle.recordFailure({ ip: `ip-${index}`, username: `user-${index}` });
      expect(throttle.size).toBeLessThanOrEqual(4);
    }

    expect(throttle.check({ ip: 'first', username: 'nobody' }).blocked).toBe(false);
    expect(throttle.check({ ip: 'ip-9', username: 'nobody' }).blocked).toBe(true);
  });
});
