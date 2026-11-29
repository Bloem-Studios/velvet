import { OfflineDocumentCacheStorage } from './cache.js';
import type { OfflineDocumentStorage, OfflineRecord } from './storage.js';

/** Account-scoped browser persistence shared by cache and synchronization owners. */
export class IndexedDBOfflineStorage implements OfflineDocumentStorage {
  private readonly database: Promise<IDBDatabase>;
  constructor(name = 'velvet-sdk-offline-v1', factory: IDBFactory = globalThis.indexedDB) {
    this.database = new Promise((resolve, reject) => {
      if (!factory) {
        reject(new Error('IndexedDB unavailable'));
        return;
      }
      const request = factory.open(name, 2);
      request.onupgradeneeded = () => {
        const db = request.result;
        // The original layout held disposable cache entries only. Never migrate a
        // cached policy into current authority or retain orphaned artwork bytes.
        if (db.objectStoreNames.contains('cache')) {
          db.deleteObjectStore('cache');
          if (db.objectStoreNames.contains('payloads')) db.deleteObjectStore('payloads');
        }
        if (!db.objectStoreNames.contains('records')) db.createObjectStore('records');
        if (!db.objectStoreNames.contains('payloads')) db.createObjectStore('payloads');
      };
      request.onerror = () => reject(request.error);
      request.onblocked = () => reject(new Error('Offline storage upgrade blocked'));
      request.onsuccess = () => {
        const db = request.result;
        db.onversionchange = () => db.close();
        resolve(db);
      };
    });
  }
  async read(scope: string, collection: string): Promise<OfflineRecord> {
    const db = await this.database;
    return new Promise((resolve, reject) => {
      const transaction = db.transaction('records', 'readonly');
      const request = transaction.objectStore('records').get([collection, scope]);
      let result: OfflineRecord = { revision: 0, data: null };
      request.onsuccess = () => {
        if (request.result !== undefined)
          result = { revision: request.result.revision, data: request.result.data };
      };
      transaction.oncomplete = () => resolve(result);
      transaction.onabort = () => reject(transaction.error);
      transaction.onerror = () => reject(transaction.error);
    });
  }
  async replace(
    scope: string,
    collection: string,
    revision: number,
    data: Uint8Array,
    payloads: ReadonlyMap<string, Uint8Array>,
    livePayloads: ReadonlySet<string>
  ): Promise<boolean> {
    if (
      data.length > 16 * 1024 * 1024 ||
      livePayloads.size > 100_000 ||
      [...livePayloads, ...payloads.keys()].some((id) => !/^[0-9a-f-]{36}$/.test(id))
    )
      throw new Error('Offline storage capacity or identity invalid');
    const db = await this.database;
    return new Promise((resolve, reject) => {
      const transaction = db.transaction(['records', 'payloads'], 'readwrite');
      const store = transaction.objectStore('records');
      const request = store.get([collection, scope]);
      let accepted = false;
      request.onsuccess = () => {
        const current = request.result?.revision ?? 0;
        if (current !== revision) return;
        const prior = new Set<string>(request.result?.livePayloads ?? []);
        if (
          !Number.isSafeInteger(current) ||
          current < 0 ||
          current >= Number.MAX_SAFE_INTEGER ||
          [...livePayloads].some((id) => !prior.has(id) && !payloads.has(id)) ||
          [...payloads.keys()].some((id) => prior.has(id))
        ) {
          transaction.abort();
          return;
        }
        const blobs = transaction.objectStore('payloads');
        for (const id of prior) if (!livePayloads.has(id)) blobs.delete([collection, scope, id]);
        for (const [id, bytes] of payloads)
          if (livePayloads.has(id)) blobs.put(bytes, [collection, scope, id]);
        store.put({ revision: current + 1, data, livePayloads: [...livePayloads] }, [
          collection,
          scope,
        ]);
        accepted = true;
      };
      transaction.oncomplete = () => resolve(accepted);
      transaction.onabort = () =>
        reject(transaction.error ?? new Error('Offline storage transaction aborted'));
      transaction.onerror = () => reject(transaction.error);
    });
  }
  async payload(scope: string, collection: string, id: string): Promise<Uint8Array | null> {
    const db = await this.database;
    return new Promise((resolve, reject) => {
      const transaction = db.transaction('payloads', 'readonly');
      const request = transaction.objectStore('payloads').get([collection, scope, id]);
      let bytes: Uint8Array | null = null;
      request.onsuccess = () => {
        bytes = request.result ?? null;
      };
      transaction.oncomplete = () => resolve(bytes);
      transaction.onabort = () => reject(transaction.error);
      transaction.onerror = () => reject(transaction.error);
    });
  }
  async close(): Promise<void> {
    (await this.database).close();
  }
}

/** Cache adapter over the same transactional store used by the account outbox. */
export class IndexedDBOfflineCacheStorage extends OfflineDocumentCacheStorage {
  private readonly storage: IndexedDBOfflineStorage;
  constructor(name = 'velvet-sdk-offline-v1', factory: IDBFactory = globalThis.indexedDB) {
    const storage = new IndexedDBOfflineStorage(name, factory);
    super(storage);
    this.storage = storage;
  }
  async close(): Promise<void> {
    await this.storage.close();
  }
}
