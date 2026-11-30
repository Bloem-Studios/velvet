// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';

import { pushAccountProfile } from '../accountProfile.js';

const user = {
  id: 'subject-1',
  name: 'Ada Lovelace',
  email: 'ada@example.test',
  profile: { sub: 'subject-1', preferred_username: 'ada' },
};

const recordingLogger = () => {
  const lines = [];
  const record =
    (level) =>
    (...args) =>
      lines.push(
        JSON.stringify([level, ...args.map((arg) => (arg instanceof Error ? arg.message : arg))])
      );
  return {
    lines,
    logger: {
      error: record('error'),
      warn: record('warn'),
      info: record('info'),
      debug: record('debug'),
    },
  };
};

describe('pushAccountProfile', () => {
  it('sends the PUT with the access token, the API version and the profile', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    await pushAccountProfile({
      baseUrl: 'https://velvet-server.example',
      accessToken: 'access-1',
      user,
      fetchImpl,
    });
    expect(fetchImpl).toHaveBeenCalledOnce();
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('https://velvet-server.example/api/v1/bloem/account-profile');
    expect(init.method).toBe('PUT');
    const headers = new Headers(init.headers);
    expect(headers.get('authorization')).toBe('Bearer access-1');
    expect(headers.get('velvet-api-version')).toBe('v1');
    expect(headers.get('content-type')).toBe('application/json');
    expect(JSON.parse(init.body)).toEqual({
      displayName: 'Ada Lovelace',
      email: 'ada@example.test',
      preferredUsername: 'ada',
    });
    expect(init.signal).toBeInstanceOf(AbortSignal);
  });

  it('sends empty strings for the fields it does not have', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    await pushAccountProfile({
      baseUrl: 'https://velvet-server.example/',
      accessToken: 'access-1',
      user: { id: 'subject-1' },
      fetchImpl,
    });
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('https://velvet-server.example/api/v1/bloem/account-profile');
    expect(JSON.parse(init.body)).toEqual({ displayName: '', email: '', preferredUsername: '' });
  });

  it('resolves on a network error and logs nothing that names the user', async () => {
    const { lines, logger } = recordingLogger();
    const fetchImpl = vi.fn().mockRejectedValue(new TypeError('fetch failed'));
    await expect(
      pushAccountProfile({
        baseUrl: 'https://velvet-server.example',
        accessToken: 'access-1',
        user,
        fetchImpl,
        logger,
      })
    ).resolves.toBeUndefined();
    expect(lines.length).toBeGreaterThan(0);
    for (const line of lines) {
      expect(line).not.toContain('ada@example.test');
      expect(line).not.toContain('Ada Lovelace');
      expect(line).not.toContain('access-1');
    }
  });

  it('resolves on a 500 and logs only the status', async () => {
    const { lines, logger } = recordingLogger();
    const fetchImpl = vi
      .fn()
      .mockResolvedValue(
        new Response(JSON.stringify({ error: { message: 'ada@example.test' } }), { status: 500 })
      );
    await expect(
      pushAccountProfile({
        baseUrl: 'https://velvet-server.example',
        accessToken: 'access-1',
        user,
        fetchImpl,
        logger,
      })
    ).resolves.toBeUndefined();
    expect(lines.join('\n')).toContain('500');
    for (const line of lines) {
      expect(line).not.toContain('ada@example.test');
      expect(line).not.toContain('Ada Lovelace');
    }
  });

  it('resolves when fetch throws synchronously or the logger itself fails', async () => {
    const fetchImpl = vi.fn(() => {
      throw new Error('boom');
    });
    const logger = {
      warn: () => {
        throw new Error('logger down');
      },
    };
    await expect(
      pushAccountProfile({
        baseUrl: 'https://velvet-server.example',
        accessToken: 'access-1',
        user,
        fetchImpl,
        logger,
      })
    ).resolves.toBeUndefined();
  });

  it('sends nothing without a server, a token or a user', async () => {
    const fetchImpl = vi.fn();
    await pushAccountProfile({ baseUrl: '', accessToken: 'access-1', user, fetchImpl });
    await pushAccountProfile({
      baseUrl: 'https://velvet-server.example',
      accessToken: '',
      user,
      fetchImpl,
    });
    await pushAccountProfile({
      baseUrl: 'https://velvet-server.example',
      accessToken: 'access-1',
      user: null,
      fetchImpl,
    });
    expect(fetchImpl).not.toHaveBeenCalled();
  });

  it('gives up after 5 seconds', async () => {
    vi.useFakeTimers();
    try {
      let signal;
      const fetchImpl = vi.fn(
        (_url, init) =>
          new Promise((_resolve, reject) => {
            signal = init.signal;
            init.signal.addEventListener('abort', () => reject(init.signal.reason));
          })
      );
      const pending = pushAccountProfile({
        baseUrl: 'https://velvet-server.example',
        accessToken: 'access-1',
        user,
        fetchImpl,
      });
      await vi.advanceTimersByTimeAsync(4_999);
      expect(signal.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(signal.aborted).toBe(true);
      await expect(pending).resolves.toBeUndefined();
    } finally {
      vi.useRealTimers();
    }
  });
});
