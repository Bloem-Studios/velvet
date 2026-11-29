import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { IDBFactory } from 'fake-indexeddb';
import { IndexedDBOfflineCacheStorage, OfflineCache } from '../dist/index.js';
const factory = new IDBFactory();
const scope = { server: 'https://velvet.example', environment: 'production', account: 'browser-a' };
const policy = JSON.parse(await readFile(new URL('../../../api/fixtures/offline-cache-policy.json', import.meta.url), 'utf8'));
const stores = Array.from({ length: 4 }, () => new IndexedDBOfflineCacheStorage('cache-fixture', factory));
try {
  const owners = stores.map(storage => new OfflineCache(scope, storage));
  await Promise.all(owners.map((cache, index) => cache.put({ library: 'a', resource: String(index) }, 'artwork', new Uint8Array([index + 1]), policy, { now: 1000, freshForMs: 2000, retainForMs: 10000 })));
  const restarted = new OfflineCache(scope, new IndexedDBOfflineCacheStorage('cache-fixture', factory));
  for (let index = 0; index < 4; index++) assert.deepEqual((await restarted.get({ library: 'a', resource: String(index) }, 'artwork', policy, { now: 1001 }))?.bytes, new Uint8Array([index + 1]));
  assert.deepEqual(await restarted.usage(), { bytes: 4, entries: 4 });
  const namespace = JSON.stringify([scope.server, scope.environment, scope.account]);
  const snapshot = await stores[0].read(namespace);
  const oldPayload = snapshot.document.entries[0].payload;
  assert.ok(await stores[0].payload(namespace, oldPayload));
  await restarted.clear();
  assert.equal(await stores[0].payload(namespace, oldPayload), null, 'removal must release stored artwork bytes');
  assert.deepEqual(await owners[0].usage(), { bytes: 0, entries: 0 });
} finally { await Promise.all(stores.map(store => store.close())); }
console.log('IndexedDB adapter: independent-owner CAS, durable snapshots, isolated payloads and atomic cleanup passed');
