import { OfflineCache, OfflineDocumentCacheStorage } from './cache.js';
import { AccountSyncOutbox } from './outbox.js';
import { OfflineDownloadManager } from './downloads.js';
import { canonicalOfflineScope, type OfflineScope } from './scope.js';
import type { OfflineDocumentStorage } from './storage.js';

export class OfflineAccountError extends Error {
  readonly code = 'cleanup_failed';
  constructor() {
    super('Offline account cleanup did not finish');
  }
}
/** One retained account owner. Use a stable authenticated sign-in generation in
 * scope.account across refresh/restart, and a fresh generation after sign-out.
 * User-data home is still explicit: device-only data never enters sync.
 * Retire on account denial/sign-out, not normal policy expiry; downloads retain
 * their separately bounded grants until expiry or a positively observed denial.
 */
export class OfflineAccountSession {
  readonly cache: OfflineCache;
  readonly sync: AccountSyncOutbox;
  readonly downloads: OfflineDownloadManager;
  private retired = false;
  constructor(
    scope: OfflineScope,
    storage: OfflineDocumentStorage,
    options: {
      clock?: () => number;
      cacheBytes?: number;
      cacheEntries?: number;
      downloadBytes?: number;
      downloadItems?: number;
    } = {}
  ) {
    const canonical = canonicalOfflineScope(scope);
    this.cache = new OfflineCache(canonical, new OfflineDocumentCacheStorage(storage), {
      bytes: options.cacheBytes ?? 64 * 1024 * 1024,
      entries: options.cacheEntries ?? 2000,
    });
    this.sync = new AccountSyncOutbox(canonical, storage);
    this.downloads = new OfflineDownloadManager(canonical, storage, {
      clock: options.clock,
      maximumBytes: options.downloadBytes,
      maximumItems: options.downloadItems,
    });
  }
  get isActive(): boolean {
    return !this.retired;
  }
  /** Invalidate every memory owner before any protected-file/network cleanup. */
  retire(): void {
    this.retired = true;
    this.downloads.retire();
    this.sync.retire();
    this.cache.retire();
  }
  /** Retryable cleanup barrier. All owners are attempted even if one store fails;
   * callers keep the retired scope until cleanup succeeds, without restoring it. */
  async close(): Promise<void> {
    this.retire();
    const results = await Promise.allSettled([
      this.downloads.close(),
      this.sync.close(),
      this.cache.close(),
    ]);
    if (results.some((result) => result.status === 'rejected')) throw new OfflineAccountError();
  }
}
