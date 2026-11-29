import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { IDBFactory } from 'fake-indexeddb';
import {
  ACCOUNT_SYNC_CATEGORIES, AccountSyncClearedError, AccountSyncOutbox, AccountSyncTransportError, IndexedDBOfflineStorage, OfflineAccountSession,
  accountSyncCategory, adoptedClearGenerations, clearGenerationCategory, clearGenerationToSend, parseClearGenerationsHeader, serializeClearGenerations,
} from '../dist/index.js';

const fixture = JSON.parse(await readFile(new URL('../../../api/fixtures/clear-generation-cases.json', import.meta.url), 'utf8'));
const policy = JSON.parse(await readFile(new URL('../../../api/fixtures/offline-cache-policy.json', import.meta.url), 'utf8'));
const authority = { policy, serverStorage: true };
const rev = digit => 'v1:' + 'a'.repeat(32) + ':' + String(digit).repeat(64);
const scope = account => ({ server: 'https://velvet.example', environment: 'production', account });
const name = account => JSON.stringify(['https://velvet.example', 'production', account]);
const full = (overrides = {}) => Object.fromEntries(ACCOUNT_SYNC_CATEGORIES.map(key => [key, overrides[key] ?? 0]));

/** Compare-and-replace documents in memory, with a hook before each read. */
class MemoryStorage {
  records = new Map();
  beforeRead = null;
  async read(scope, collection) {
    if (this.beforeRead) await this.beforeRead(scope, collection);
    const record = this.records.get(`${collection}|${scope}`);
    return record ? { revision: record.revision, data: record.data } : { revision: 0, data: null };
  }
  async replace(scope, collection, revision, data) {
    const key = `${collection}|${scope}`;
    const current = this.records.get(key)?.revision ?? 0;
    if (current !== revision) return false;
    this.records.set(key, { revision: current + 1, data: new Uint8Array(data) });
    return true;
  }
  async payload() { return null; }
  json(scope, collection) {
    const record = this.records.get(`${collection}|${scope}`);
    return record ? JSON.parse(new TextDecoder().decode(record.data)) : null;
  }
  put(scope, collection, value) {
    const key = `${collection}|${scope}`;
    this.records.set(key, { revision: (this.records.get(key)?.revision ?? 0) + 1, data: new TextEncoder().encode(JSON.stringify(value)) });
  }
}

// 1. Category mapping: every operation and sync target, and clears carry none.
assert.deepEqual([...ACCOUNT_SYNC_CATEGORIES], fixture.categories, 'canonical order');
for (const operation of fixture.operations)
  assert.equal(clearGenerationCategory(operation), operation.category, `${operation.operationId} ${operation.kind ?? operation.action ?? operation.operation ?? ''}`);
for (const target of fixture.syncTargets)
  assert.equal(accountSyncCategory(target), target.category, `${target.kind} ${target.entityKind ?? ''}`);
for (const clear of fixture.clears) {
  assert.equal(clearGenerationCategory(clear), null, `${clear.operationId} is a clear and sends no generation`);
  assert.ok(clear.bumps.every(key => fixture.categories.includes(key)));
}
assert.throws(() => accountSyncCategory({ kind: 'entity_favorite', entityKind: 'scenes' }));

// 2. Header parsing and serializing.
for (const item of fixture.parse) {
  const parsed = parseClearGenerationsHeader(item.header);
  if (item.valid) assert.deepEqual(parsed, item.generations, item.name);
  else assert.equal(parsed, null, item.name);
}
assert.deepEqual(parseClearGenerationsHeader(null), {}, 'an absent header learns nothing');
for (const item of fixture.serialize) {
  assert.equal(serializeClearGenerations(item.generations), item.header);
  assert.deepEqual(parseClearGenerationsHeader(item.header), item.generations, 'serialized headers parse back');
}

// 3. Adoption.
for (const item of fixture.adopt) {
  // The native helpers report a lower refusal and lower only on a confirmed compare-and-set
  // (lowerRefusals, confirm); the TypeScript outbox still adopts a refusal's lower value at once.
  if (item.lowerRefusals) continue;
  const adoption = adoptedClearGenerations(item.held, item.learned, item.source === 'refusal' ? item.category : undefined);
  assert.deepEqual(adoption.generations, item.result, item.name);
  assert.deepEqual(adoption.changed, item.changed, item.name);
}

// 5. Before writing: a write needs its category's generation.
for (const item of fixture.beforeWriting) {
  const sends = clearGenerationToSend(item.held, item.category);
  assert.equal(sends !== null, item.canWrite);
  if (item.canWrite) assert.equal(sends, item.sends);
}

// 4. Effects, through the journal: a changed category drops its queued changes in every state and
// the server values its observations remember, and nothing of another category.
const targets = {
  resume: { kind: 'resume', libraryId: 'library-a', id: 'scene-a' },
  scene_favorites: { kind: 'scene_favorite', libraryId: 'library-a', id: 'scene-a' },
  'entity_favorites.performers': { kind: 'entity_favorite', entityKind: 'performers', id: 'performer-a' },
  'entity_favorites.studios': { kind: 'entity_favorite', entityKind: 'studios', id: 'studio-a' },
  'entity_favorites.tags': { kind: 'entity_favorite', entityKind: 'tags', id: 'tag-a' },
  playlists: { kind: 'playlist', id: 'playlist-a' },
  history: { kind: 'history', id: 'scene-a' },
  settings: { kind: 'setting', id: 'visual' },
};
const synced = Object.keys(targets);
const held = Object.fromEntries(synced.map((key, index) => [key, index + 1]));
for (const [index, item] of fixture.effects.cases.entries()) {
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope(`effects-${index}`), storage);
  for (const key of synced) {
    await outbox.enqueue(targets[key], key === 'settings' ? { value: { theme: 'dark' } } : { a: 1 }, rev(1), authority, 1000, held[key]);
    await outbox.enqueue(targets[key], key === 'settings' ? { value: { theme: 'light' } } : { a: 2 }, rev(1), authority, 1001, held[key]);
  }
  // One change of every category is in flight and comes back in a stopped state.
  await outbox.flush(async input => input.target.kind === 'resume'
    ? { status: 'conflict', revision: rev(2), value: null, clearGenerations: full(held) }
    : Promise.reject(new AccountSyncTransportError('invalid')), () => authority, () => 1002, 20);
  const events = [];
  outbox.onCleared((changes, dropped) => events.push({ changes, dropped }));
  // Device-only data of the same account scope (a collection the journal does not own).
  const deviceOnly = { playbackProgress: [{ sceneId: 'scene-a', positionSeconds: 42 }], favorites: { performers: ['performer-a'] } };
  storage.put(name(`effects-${index}`), 'device-only', deviceOnly);
  const deviceOnlyBefore = storage.records.get(`device-only|${name(`effects-${index}`)}`);
  const bumped = Object.fromEntries(item.changed.map(key => [key, held[key] + 1]));
  const adoption = await outbox.adoptClearGenerations({ ...held, ...bumped });
  assert.deepEqual([...adoption.changed].sort(), [...item.changed].sort());
  const remaining = await outbox.pending(authority, 1003);
  const categories = new Set(remaining.map(entry => accountSyncCategory(entry.target)));
  for (const key of synced) assert.equal(categories.has(key), !item.dropsQueuedEditsOf.includes(key), `${item.changed} keeps or drops ${key}`);
  assert.equal(adoption.dropped.length, item.dropsQueuedEditsOf.length * 2 - (item.dropsQueuedEditsOf.includes('resume') ? 1 : 0));
  const observed = storage.json(name(`effects-${index}`), 'outbox').observations.map(observation => accountSyncCategory(observation.target));
  for (const key of item.dropsServerCopiesOf) assert.ok(!observed.includes(key), `the observation of ${key} is forgotten`);
  assert.equal(events.length, item.changed.length ? 1 : 0);
  // Counted viewing sessions exist only in the native helpers; the TypeScript journal holds none.
  // Device-only data is kept: the same record, at the same revision, with the same bytes.
  assert.ok(item.keepsDeviceOnly);
  assert.equal(storage.records.get(`device-only|${name(`effects-${index}`)}`), deviceOnlyBefore);
  assert.deepEqual(storage.json(name(`effects-${index}`), 'device-only'), deviceOnly);
}

// The sidecar: entries queued before it existed are dropped on the first open.
{
  const source = new MemoryStorage();
  const old = new AccountSyncOutbox(scope('legacy'), source);
  await old.enqueue(targets.settings, { value: { theme: 'dark' } }, rev(1), authority, 1000, 0);
  const storage = new MemoryStorage();
  storage.put(name('legacy'), 'outbox', source.json(name('legacy'), 'outbox'));
  const opened = new AccountSyncOutbox(scope('legacy'), storage);
  assert.deepEqual(await opened.pending(authority, 1001), [], 'a journal without a sidecar has no change with a known generation');
  assert.deepEqual(storage.json(name('legacy'), 'outbox-clear'), { version: 1, generations: {}, adopting: [] });
}

// An adoption interrupted after its sidecar write is finished by the next open.
{
  const storage = new MemoryStorage();
  const first = new AccountSyncOutbox(scope('interrupted'), storage);
  await first.enqueue(targets.history, { plays: 1 }, rev(1), authority, 1000, 2);
  await first.enqueue(targets.settings, { value: { theme: 'dark' } }, rev(1), authority, 1000, 4);
  storage.put(name('interrupted'), 'outbox-clear', { version: 1, generations: { history: 3, settings: 4 }, adopting: ['history'] });
  const reopened = new AccountSyncOutbox(scope('interrupted'), storage);
  const events = [];
  reopened.onCleared((changes, dropped) => events.push({ changes, dropped: dropped.map(entry => entry.target.kind) }));
  assert.deepEqual((await reopened.pending(authority, 1001)).map(entry => entry.target.kind), ['setting']);
  assert.deepEqual(storage.json(name('interrupted'), 'outbox-clear'), { version: 1, generations: { history: 3, settings: 4 }, adopting: [] });
  assert.deepEqual(events, [{ changes: { history: 3 }, dropped: ['history'] }]);
  assert.deepEqual(await reopened.clearGenerations(), { history: 3, settings: 4 });
}

// Enqueue: a token not held is adopted; another token is refused (cleared); the admission runs
// inside the mutation and its refusal queues nothing.
{
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope('enqueue'), storage);
  await outbox.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1000, 5);
  assert.deepEqual(await outbox.clearGenerations(), { settings: 5 }, 'the token of a category not held is learned');
  await assert.rejects(outbox.enqueue(targets.settings, { value: { a: 2 } }, null, authority, 1001, 4), error => error.code === 'cleared');
  await assert.rejects(outbox.enqueuePatch(targets.settings, { set: { b: 1 } }, authority, 1001, 6), error => error.code === 'cleared');
  await assert.rejects(outbox.enqueue(targets.settings, { value: { a: 2 } }, null, authority, 1001, -1), error => error.code === 'invalid');
  const requests = [];
  await assert.rejects(outbox.enqueue(targets.settings, { value: { a: 2 } }, null, authority, 1001, 5, request => { requests.push(request); return false; }),
    error => error.code === 'refused');
  assert.equal(requests.length, 1);
  assert.equal(requests[0].phase, 'enqueue'); assert.equal(requests[0].category, 'settings'); assert.equal(requests[0].clearGeneration, 5);
  assert.equal((await outbox.pending(authority, 1002)).length, 1, 'refused changes queue nothing');

  // A clear adopted by another owner between the journal read and the sidecar read refuses it.
  const other = new AccountSyncOutbox(scope('enqueue'), storage);
  // learnToken reads the sidecar first: let it pass once, then race the mutation's read.
  let reads = 0;
  storage.beforeRead = async (_scope, collection) => {
    if (collection !== 'outbox-clear') return;
    if (++reads !== 2) return;
    storage.beforeRead = null;
    await other.adoptClearGenerations({ settings: 6 });
  };
  await assert.rejects(outbox.enqueue(targets.settings, { value: { a: 3 } }, null, authority, 1003, 5), error => error.code === 'cleared');
  assert.deepEqual(await outbox.pending(authority, 1004), [], 'the other owner dropped the earlier settings change');
}

// Claim and send: the mutation carries the generation; admission at claim leaves a change
// pending; a refused send gate withholds it (released unsent, attempt returned, no backoff).
{
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope('claim'), storage);
  await outbox.enqueue(targets.history, { plays: 1 }, rev(1), authority, 1000, 2);
  await outbox.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1001, 7);
  const sent = [];
  const claims = [];
  const applied = await outbox.flush(async (input, _signal, gate) => {
    if (!gate()) throw new Error('withheld');
    sent.push(input);
    return { status: 'applied', revision: rev(2), clearGenerations: full({ history: 2, settings: 7 }) };
  }, () => authority, () => 1002, 10, request => { if (request.phase === 'claim') claims.push(request.category); return request.category !== 'history'; });
  assert.equal(applied, 1);
  assert.deepEqual(sent.map(input => [input.target.kind, input.clearGeneration]), [['setting', 7]]);
  assert.deepEqual(claims, ['history', 'settings'], 'a change refused at claim is skipped, not retried in the same flush');
  let [history] = await outbox.pending(authority, 1003);
  assert.equal(history.state, 'pending'); assert.equal(history.attempts, 0);

  // The gate refuses: nothing is sent.
  let fetched = 0;
  await outbox.flush(async (input, _signal, gate) => { if (gate()) fetched++; return { status: 'applied', revision: rev(3), clearGenerations: full() }; },
    () => authority, () => 1004, 10, request => request.phase !== 'send');
  assert.equal(fetched, 0);
  [history] = await outbox.pending(authority, 1005);
  assert.equal(history.state, 'pending'); assert.equal(history.attempts, 0, 'a withheld change gets its attempt back');
  assert.equal(history.nextAttemptAt, 1000, 'a withheld change takes no backoff');

  // An adoption while the request is being prepared closes the gate.
  let gateAfterAdoption;
  await outbox.flush(async (input, _signal, gate) => {
    await outbox.adoptClearGenerations({ history: 3 });
    gateAfterAdoption = gate();
    throw new Error('not sent');
  }, () => authority, () => 1006);
  assert.equal(gateAfterAdoption, false, 'the gate follows the in-memory generations');
  assert.deepEqual(await outbox.pending(authority, 1007), [], 'the adoption dropped the change');
}

// A 409 user_data_erased: the refusal is adopted, the change dropped with every change of a
// changed category, onCleared called, and the flush carries on.
{
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope('refusal'), storage);
  await outbox.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1000, 4);
  await outbox.enqueue({ kind: 'setting', id: 'preferences' }, { value: { b: 1 } }, rev(1), authority, 1001, 4);
  await outbox.enqueue(targets.history, { plays: 1 }, rev(1), authority, 1002, 2);
  await outbox.enqueue(targets.playlists, { name: 'A' }, rev(1), authority, 1003, 1);
  const events = [];
  outbox.onCleared((changes, dropped) => events.push({ changes, dropped: dropped.map(entry => entry.target.id) }));
  const sent = [];
  const applied = await outbox.flush(async input => {
    sent.push(input.target.kind);
    if (input.target.kind === 'setting') throw new AccountSyncClearedError('settings', full({ settings: 5, history: 1, playlists: 1 }));
    return { status: 'applied', revision: rev(2), clearGenerations: full({ settings: 5, history: 2, playlists: 1 }) };
  }, () => authority, () => 1004);
  assert.deepEqual(sent, ['setting', 'history', 'playlist'], 'the flush carries on after the refusal');
  assert.equal(applied, 2);
  assert.deepEqual(events, [{ changes: { settings: 5 }, dropped: ['visual', 'preferences'] }]);
  assert.deepEqual(await outbox.clearGenerations(), full({ settings: 5, history: 2, playlists: 1 }), 'a refusal never lowers another category');

  // A refusal naming the held value changes nothing, and its write is still dropped.
  await outbox.enqueue(targets.history, { plays: 1 }, rev(2), authority, 1005, 2);
  await outbox.flush(async () => { throw new AccountSyncClearedError('history', full({ settings: 5, history: 2, playlists: 1 })); }, () => authority, () => 1006);
  assert.deepEqual(await outbox.pending(authority, 1007), []);
  assert.deepEqual(events.at(-1).changes, {});
  // A refusal adopts its category even when lower.
  await outbox.enqueue(targets.history, { plays: 1 }, rev(2), authority, 1008, 2);
  await outbox.flush(async () => { throw new AccountSyncClearedError('history', full({ settings: 5, history: 0, playlists: 1 })); }, () => authority, () => 1009);
  assert.equal((await outbox.clearGenerations()).history, 0);
}

// refresh adopts greater values from AccountSyncResult.clearGenerations; a read whose own category
// changed is still recorded.
{
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope('refresh'), storage);
  await outbox.enqueue(targets.history, { plays: 1 }, rev(1), authority, 1000, 2);
  await outbox.enqueue(targets.playlists, { name: 'A' }, rev(1), authority, 1001, 1);
  const snapshot = await outbox.refresh(targets.settings, async () => ({ status: 'read', revision: rev(3), value: { value: { a: 1 } },
    clearGenerations: full({ history: 3, playlists: 0, settings: 0 }) }), () => authority, () => 1002);
  assert.deepEqual(snapshot.value, { value: { a: 1 } });
  assert.deepEqual((await outbox.pending(authority, 1003)).map(entry => entry.target.kind), ['playlist'], 'history was cleared elsewhere; playlists never lower');
  await outbox.enqueue(targets.settings, { value: { a: 2 } }, null, authority, 1004, 0);
  await outbox.flush(async () => { throw new AccountSyncTransportError('network'); }, () => authority, () => 1005);
  const read = await outbox.refresh({ kind: 'setting', id: 'preferences' }, async () => ({ status: 'read', revision: rev(4), value: null,
    clearGenerations: full({ history: 3, playlists: 1, settings: 1 }) }), () => authority, () => 1006);
  assert.equal(read.revision, rev(4), 'a read under the adopted generation is recorded');
  assert.deepEqual((await outbox.pending(authority, 1007)).map(entry => entry.target.kind), ['playlist']);
}

// Through IndexedDB and the account session, as Web uses it.
{
  const storage = new IndexedDBOfflineStorage('clear-generations', new IDBFactory());
  const session = new OfflineAccountSession(scope('indexeddb'), storage);
  await session.sync.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1000, 1);
  const tab = new OfflineAccountSession(scope('indexeddb'), storage);
  await tab.sync.adoptClearGenerations({ settings: 2 });
  assert.deepEqual(await session.sync.pending(authority, 1001), []);
  assert.deepEqual(await session.sync.clearGenerations(), { settings: 2 });
  await session.close();
  await storage.close();
}


// Overlapping finishers (IndexedDB): a finisher whose journal write lost its CAS to another owner
// that finished the adoption and then queued a change made after the clear never drops that
// change: every attempt reads the sidecar again, and a change queued under the generation now
// held is kept.
{
  const base = new IndexedDBOfflineStorage('clear-generations-finishers', new IDBFactory());
  let pauseOutboxWrite = null;
  const paused = {
    read: (scope, collection) => base.read(scope, collection),
    payload: (scope, collection, id) => base.payload(scope, collection, id),
    async replace(scope, collection, revision, data, payloads, live) {
      if (collection === 'outbox' && pauseOutboxWrite) { const pause = pauseOutboxWrite; pauseOutboxWrite = null; await pause(); }
      return base.replace(scope, collection, revision, data, payloads, live);
    },
  };
  const finisherA = new AccountSyncOutbox(scope('finishers'), paused);
  const ownerB = new AccountSyncOutbox(scope('finishers'), base);
  await ownerB.enqueue(targets.settings, { value: { before: true } }, rev(1), authority, 1000, 1);
  // An adoption that stopped after its sidecar write (step 1).
  const side = await base.read(name('finishers'), 'outbox-clear');
  assert.ok(await base.replace(name('finishers'), 'outbox-clear', side.revision,
    new TextEncoder().encode(JSON.stringify({ version: 1, generations: { settings: 2 }, adopting: ['settings'] })), new Map(), new Set()));
  let releaseA; let arrivedA;
  const arrived = new Promise(resolve => { arrivedA = resolve; });
  pauseOutboxWrite = () => { arrivedA(); return new Promise(resolve => { releaseA = resolve; }); };
  // A starts finishing (it read the journal and the sidecar, and is about to write).
  const finishing = finisherA.pending(authority, 1001);
  await arrived;
  // B finishes the same adoption and queues a change made after the clear.
  assert.deepEqual(await ownerB.pending(authority, 1002), []);
  await ownerB.enqueue(targets.settings, { value: { after: true } }, rev(5), authority, 1003, 2);
  releaseA();
  const seenByA = await finishing;
  assert.deepEqual(seenByA.map(entry => entry.value), [{ value: { after: true } }], 'a stale finisher kept the change made after the clear');
  assert.deepEqual((await ownerB.pending(authority, 1004)).map(entry => [entry.value, entry.clearGeneration]), [[{ value: { after: true } }, 2]]);
  await base.close();
}

// Another owner's adoption closes a send gate opened before it (two owners, shared storage): the
// transport revalidates the gate as its last await before fetch, and sends nothing.
{
  const storage = new IndexedDBOfflineStorage('clear-generations-gate', new IDBFactory());
  const sender = new AccountSyncOutbox(scope('gate'), storage);
  const other = new AccountSyncOutbox(scope('gate'), storage);
  await sender.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1000, 1);
  let fetched = 0; let releaseSender; let claimed;
  const claim = new Promise(resolve => { claimed = resolve; });
  const flushing = sender.flush(async (input, _signal, gate) => {
    claimed();
    await new Promise(resolve => { releaseSender = resolve; });
    await gate.revalidate();
    if (!gate()) throw new Error('withheld');
    fetched++;
    return { status: 'applied', revision: rev(2), clearGenerations: full({ settings: 1 }) };
  }, () => authority, () => 1001);
  await claim;
  await other.adoptClearGenerations({ settings: 2 });
  releaseSender();
  await flushing;
  assert.equal(fetched, 0, 'another owner\'s adoption closed the gate');
  assert.deepEqual(await sender.pending(authority, 1002), [], 'the adoption dropped the change');
  await storage.close();
}

// A missing or partial generation map is not something to learn from: a receipt or a refusal
// without its category's generation is not recorded and that category waits until the
// generations are read again; a read without it, or under an earlier generation, is not kept.
{
  const storage = new MemoryStorage();
  const outbox = new AccountSyncOutbox(scope('partial'), storage);
  await outbox.enqueue(targets.settings, { value: { a: 1 } }, rev(1), authority, 1000, 3);
  await outbox.enqueue(targets.history, { plays: 1 }, rev(1), authority, 1000, 1);
  const sent = [];
  await outbox.flush(async input => {
    sent.push(input.target.kind);
    return input.target.kind === 'setting'
      ? { status: 'applied', revision: rev(2), clearGenerations: { history: 1 } }
      : { status: 'applied', revision: rev(2), clearGenerations: full({ settings: 3, history: 1 }) };
  }, () => authority, () => 1001);
  assert.deepEqual(sent, ['setting', 'history']);
  assert.deepEqual(outbox.staleClearGenerations(), [], 'the history receipt reported settings again');
  let [settings] = await outbox.pending(authority, 1002);
  assert.equal(settings.state, 'pending', 'a receipt without its category\'s generation is not recorded');

  await outbox.retry(settings.id, authority, 1003);
  await outbox.flush(async () => { throw new AccountSyncClearedError('settings', { history: 1 }); }, () => authority, () => 1003);
  assert.deepEqual(outbox.staleClearGenerations(), ['settings'], 'a refusal without a usable map leaves settings unknown');
  [settings] = await outbox.pending(authority, 1004);
  assert.equal(settings.state, 'pending');
  await outbox.retry(settings.id, authority, 1005);
  let calls = 0;
  await outbox.flush(async () => { calls++; return { status: 'applied', revision: rev(3), clearGenerations: full({ settings: 3 }) }; }, () => authority, () => 1005);
  assert.equal(calls, 0, 'a category whose generation is unknown is not sent');
  // The generations are read again (GET /api/v1/user-data): settings is sent.
  await outbox.adoptClearGenerations(full({ settings: 3, history: 1 }));
  await outbox.flush(async () => { calls++; return { status: 'applied', revision: rev(3), clearGenerations: full({ settings: 3, history: 1 }) }; }, () => authority, () => 1006);
  assert.equal(calls, 1);
  assert.deepEqual(await outbox.pending(authority, 1007), []);

  await assert.rejects(outbox.refresh(targets.playlists, async () => ({ status: 'read', revision: rev(4), value: null, clearGenerations: { history: 1 } }),
    () => authority, () => 1008), error => error.code === 'invalid', 'a read that does not name its category\'s generation is not kept');
  assert.equal(await outbox.refresh(targets.settings, async () => ({ status: 'read', revision: rev(4), value: { value: { stale: true } },
    clearGenerations: full({ settings: 2, history: 1 }) }), () => authority, () => 1009), null, 'a read under an earlier generation is not kept');
}

console.log('clear generations: shared fixture (mapping, header, adoption, effects, before writing), sidecar, admission, claim, send gate, 409 and refresh adoption, overlapping finishers, two-owner gate and partial maps passed');
