import assert from 'node:assert/strict';
import { mkdtemp, mkdir, readdir, readFile, writeFile, rename, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createHash, randomUUID } from 'node:crypto';
import { OfflineCache, OfflineCacheError } from '../dist/index.js';

// Only the atomic storage protocol is supplied here. All cache admission, identity,
// freshness, eviction and invalidation behavior runs through the production SDK.
const root = await mkdtemp(join(tmpdir(), 'velvet-sdk-cache-'));
let storageTail = Promise.resolve();
const file = scope => join(root, createHash('sha256').update(scope).digest('hex'));
const storage = {
  async read(scope) {
    try { return JSON.parse(await readFile(file(scope), 'utf8')); }
    catch (error) { if (error.code === 'ENOENT') return { revision: 0, document: null }; throw error; }
  },
  replace(scope, revision, document, payloads) {
    const operation = storageTail.then(async () => {
      if ((await this.read(scope)).revision !== revision) return false;
      const path = file(scope);
      const directory = path + '.payloads';
      await mkdir(directory, { recursive: true, mode: 0o700 });
      for (const [id, bytes] of payloads) await writeFile(join(directory, id), bytes, { mode: 0o600 });
      const temporary = path + randomUUID();
      await writeFile(temporary, JSON.stringify({ revision: revision + 1, document }), { mode: 0o600 });
      await rename(temporary, path);
      const live = new Set(document.entries.map(entry => entry.payload));
      for (const id of await readdir(directory)) if (!live.has(id)) await rm(join(directory, id));
      return true;
    });
    storageTail = operation.catch(() => {});
    return operation;
  },
  async payload(scope, id) {
    try { return new Uint8Array(await readFile(join(file(scope) + '.payloads', id))); }
    catch (error) { if (error.code === 'ENOENT') return null; throw error; }
  },
};
const scope = { server: 'https://velvet.example', environment: 'production', account: 'actor-a' };
const key = { library: 'library-a', resource: 'scene-a' };
const policy = JSON.parse(await readFile(new URL('../../../api/fixtures/offline-cache-policy.json', import.meta.url), 'utf8'));
try {
  const first = new OfflineCache(scope, storage);
  await first.put(key, 'metadata', new Uint8Array([1, 2, 3]), policy, { now: 1_000, freshForMs: 2_000, retainForMs: 120_000 });
  const restarted = new OfflineCache(scope, storage);
  const fresh = await restarted.get(key, 'metadata', policy, { now: 2_000 });
  assert.deepEqual(fresh?.bytes, new Uint8Array([1, 2, 3]), 'restart must read the persisted admitted snapshot');
  assert.equal(fresh.freshness, 'fresh');
  const shorterTTL = { ...policy, cacheTtlSeconds: 1 };
  assert.equal(await restarted.get(key, 'metadata', shorterTTL, { now: 2000 }), null, 'a tighter current TTL must not call an older snapshot fresh');
  assert.equal((await restarted.get(key, 'metadata', shorterTTL, { now: 2000, allowStale: true }))?.freshness, 'stale');
  fresh.bytes[0] = 99;
  assert.deepEqual((await restarted.get(key, 'metadata', policy, { now: 2000 }))?.bytes, new Uint8Array([1, 2, 3]));
  const reordered = new OfflineCache({ account: scope.account, environment: scope.environment, server: scope.server + '/' }, storage);
  assert.deepEqual((await reordered.get(key, 'metadata', policy, { now: 2_001 }))?.bytes, new Uint8Array([1, 2, 3]));
  assert.equal(await restarted.get(key, 'metadata', policy, { now: 3_001 }), null);
  assert.equal((await restarted.get(key, 'metadata', policy, { now: 3_001, allowStale: true }))?.freshness, 'stale');
  const otherAccount = new OfflineCache({ ...scope, account: 'actor-b' }, storage);
  const otherServer = new OfflineCache({ ...scope, server: 'https://other.example' }, storage);
  const demo = new OfflineCache({ ...scope, environment: 'demo' }, storage);
  for (const [other, grant] of [[otherAccount, policy], [otherServer, policy], [demo, { ...policy, environment: 'demo' }]]) assert.equal(await other.get(key, 'metadata', grant, { now: 2_000 }), null);
  await restarted.put(key, 'artwork', new Uint8Array([9]), policy, { now: 2_100, freshForMs: 2000, retainForMs: 20000 });
  const noImages = { ...policy, revision: 2, rules: { ...policy.rules, imagesAllowed: false } };
  assert.equal(await restarted.get(key, 'artwork', noImages, { now: 2_200 }), null);
  assert.equal(await restarted.get(key, 'artwork', policy, { now: 2_300 }), null, 'revoked images cannot reappear from retained bytes');
  assert.ok(await restarted.get(key, 'metadata', noImages, { now: 2_300 }));
  assert.equal(await restarted.get(key, 'metadata', policy, { now: 60_001, allowStale: true }), null);
  assert.equal(await restarted.get(key, 'metadata', { ...policy, expiresAt: new Date(120000).toISOString() }, { now: 60_002, allowStale: true }), null);

  const bounded = new OfflineCache({ ...scope, account: 'bounded' }, storage, { bytes: 5, entries: 2 });
  const put = (resource, bytes, now) => bounded.put({ ...key, resource }, 'metadata', new Uint8Array(bytes), policy, { now, freshForMs: 2000, retainForMs: 10000 });
  await put('a', [1, 2], 1000); await put('b', [3, 4], 1001);
  await bounded.get({ ...key, resource: 'a' }, 'metadata', policy, { now: 1002 });
  await put('c', [5, 6], 1003);
  assert.equal(await bounded.get({ ...key, resource: 'b' }, 'metadata', policy, { now: 1004 }), null);
  assert.deepEqual(await bounded.usage(), { bytes: 4, entries: 2 });
  await assert.rejects(put('too-large', [1,2,3,4,5,6], 1005), error => error instanceof OfflineCacheError && error.code === 'capacity');
  assert.deepEqual(await bounded.usage(), { bytes: 4, entries: 2 });
  await bounded.close();
  await assert.rejects(bounded.get(key, 'metadata', policy, { now: 1006 }), error => error.code === 'closed');
  await assert.rejects(new OfflineCache({ ...scope, account: 'bounded' }, storage).usage(), error => error.code === 'closed');

  const retiredScope={...scope,account:'retirement-race'};
  const retiring=new OfflineCache(retiredScope,storage);
  await retiring.put(key,'metadata',new Uint8Array([7]),policy,{now:1000,freshForMs:2000,retainForMs:10000});
  let releasePayload;
  const heldStorage={...storage,async payload(...args) {const value=await storage.payload(...args);await new Promise(resolve=>{releasePayload=resolve;});return value;}};
  const earlier=new OfflineCache(retiredScope,heldStorage);
  const lateRead=earlier.get(key,'metadata',policy,{now:1001});
  while(!releasePayload) await new Promise(resolve=>setImmediate(resolve));
  await retiring.close();releasePayload();
  await assert.rejects(lateRead,error=>error.code==='closed','a different owner retired while payload I/O was suspended');
  await assert.rejects(earlier.put(key,'metadata',new Uint8Array([8]),policy,{now:1002,freshForMs:2000,retainForMs:10000}),error=>error.code==='closed');
  const scoped=new OfflineCache({...scope,account:'library-policy'},storage);
  const otherKey={...key,library:'library-b'};
  for(const target of [key,otherKey]) await scoped.put(target,'gallery_artwork',new Uint8Array([1]),policy,{now:1000,freshForMs:2000,retainForMs:10000});
  const noGalleries={...policy,rules:{...policy.rules,galleriesAllowed:false}};
  assert.equal(await scoped.get(key,'gallery_artwork',noGalleries,{now:1001}),null);
  assert.deepEqual((await scoped.get(otherKey,'gallery_artwork',policy,{now:1002})).bytes,new Uint8Array([1]),'one library denial erased another library cache');
  let releaseWrite,hold=true,current=true;
  const delayedStorage={...storage,async read(...args) {const value=await storage.read(...args);if(hold){hold=false;await new Promise(resolve=>{releaseWrite=resolve;});}return value;}};
  const obsolete=new OfflineCache({...scope,account:'late-policy'},delayedStorage);
  const obsoleteWrite=obsolete.put(key,'metadata',new Uint8Array([2]),policy,{now:1000,freshForMs:2000,retainForMs:10000,isCurrent:()=>current});
  while(!releaseWrite) await new Promise(resolve=>setImmediate(resolve));
  current=false;releaseWrite();
  await assert.rejects(obsoleteWrite,error=>error.code==='denied');
  assert.deepEqual(await obsolete.usage(),{bytes:0,entries:0},'obsolete policy published a late cache fill');

} finally { await rm(root, { recursive: true, force: true }); }
console.log('offline cache: restart, scope isolation, freshness, policy purge, LRU, bounds and retirement passed');
