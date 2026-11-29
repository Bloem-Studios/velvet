// @vitest-environment node
import { afterEach, describe, expect, it } from 'vitest';

import redisClient from '../redis.js';

// node-redis 5 scanIterator() yields one array of keys per SCAN reply, not single keys.
const fakeClient = (batches) => ({
  async *scanIterator() {
    for (const batch of batches) yield batch;
  },
});

describe('redis key scanning', () => {
  const original = { client: redisClient.client, isConnected: redisClient.isConnected };

  afterEach(() => {
    redisClient.client = original.client;
    redisClient.isConnected = original.isConnected;
  });

  it.each(['keys', 'keysStrict'])('%s flattens SCAN batches into a list of keys', async (method) => {
    redisClient.client = fakeClient([['sess:a', 'sess:b'], [], ['sess:c']]);
    redisClient.isConnected = true;

    await expect(redisClient[method]('sess:*')).resolves.toEqual(['sess:a', 'sess:b', 'sess:c']);
  });
});
