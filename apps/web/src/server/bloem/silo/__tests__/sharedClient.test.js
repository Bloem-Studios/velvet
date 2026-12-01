import { describe, expect, it, vi } from 'vitest';

import { contentIds, createIdMap } from '../ids.js';
import { problemBody } from '../problem.js';
import { createUserCoreClient, CoreRequestError } from '../userCore.js';

const memoryStore = () => {
  const values = new Map();
  let counter = 0;
  return {
    values,
    get: async (key) => (values.has(key) ? JSON.parse(values.get(key)) : null),
    set: async (key, value) => values.set(key, JSON.stringify(value)),
    setIfAbsent: async (key, value) => (values.has(key) ? false : (values.set(key, String(value)), true)),
    incr: async () => (counter += 1),
  };
};

describe('Silo client shared pieces', () => {
  it('maps uuids to stable decimal ids both ways, per kind', async () => {
    const ids = createIdMap({ store: memoryStore() });
    const a = '0a2b3c4d-0000-4000-8000-000000000001';
    const b = '0a2b3c4d-0000-4000-8000-000000000002';
    expect(await ids.toDecimal('file', a)).toBe('1');
    expect(await ids.toDecimal('file', b)).toBe('2');
    expect(await ids.toDecimal('file', a)).toBe('1');
    expect(await ids.fromDecimal('file', '2')).toBe(b);
    expect(await ids.fromDecimal('file', '02')).toBeNull();
    expect(await ids.fromDecimal('person', '1')).toBeNull();
  });

  it('round-trips content ids', () => {
    const scene = '0a2b3c4d-0000-4000-8000-0000000000aa';
    expect(contentIds.parse(contentIds.movie(scene))).toEqual({ type: 'movie', sceneId: scene });
    expect(contentIds.parse(contentIds.season(scene, 2024))).toEqual({ type: 'season', studioId: scene, year: 2024 });
    expect(contentIds.parse('movie-tmdb-12')).toBeNull();
  });

  it('writes problem documents with the members Silo apps decode', () => {
    expect(problemBody(404, 'not_found')).toMatchObject({
      type: expect.stringMatching(/\/not_found$/),
      title: 'Not Found',
      status: 404,
      detail: expect.any(String),
    });
  });

  it('calls Core as the credential owner and maps errors', async () => {
    const fetchImpl = vi.fn(async () =>
      new Response(JSON.stringify({ error: { code: 'not_found' } }), {
        status: 404,
        headers: { 'content-type': 'application/json' },
      })
    );
    const client = createUserCoreClient({ baseUrl: 'http://core/', protocolServiceToken: 'service', fetchImpl });
    const user = client.forCredential({ username: 'jim', code: 'abc' });
    await expect(user.send('GET', '/api/v1/scenes/x', { query: { a: ['1', '2'] } })).rejects.toBeInstanceOf(
      CoreRequestError
    );
    const [url, init] = fetchImpl.mock.calls[0];
    expect(url).toBe('http://core/api/v1/scenes/x?a=1&a=2');
    expect(init.headers.Authorization).toBe('Bearer service');
    expect(init.headers['Velvet-Device-Credential']).toBe(Buffer.from('jim:abc').toString('base64'));
  });
});
