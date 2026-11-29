import { createCollection, localStorageCollectionOptions } from '@tanstack/react-db';

import { accountStorageKey, lastAccountDigest, resolveAccountDigest } from './accountBuckets';

// The TanStack DB collections behind Browser-Stored Data. Kept apart from accountBuckets so
// the startup path (which only resolves the account digest) does not load TanStack DB.

export const createLocalCollection = <T extends object>(options: {
  id: string;
  storageKey: string;
  getKey: (item: T) => string;
}) => createCollection(localStorageCollectionOptions<T, string>(options));

export type LocalCollection<T extends object> = ReturnType<typeof createLocalCollection<T>>;

/**
 * One persisted TanStack collection per account, sharing a shape. The signed-out bucket is
 * `base`; account buckets are created on first use.
 */
export const accountCollections = <T extends object>(
  base: LocalCollection<T>,
  options: { id: string; storageKey: string; getKey: (item: T) => string }
) => {
  const buckets = new Map<string, LocalCollection<T>>();
  const forDigest = (digest: string | null): LocalCollection<T> => {
    if (!digest) return base;
    let bucket = buckets.get(digest);
    if (!bucket) {
      bucket = createLocalCollection<T>({
        id: `${options.id}-${digest}`,
        storageKey: accountStorageKey(options.storageKey, digest),
        getKey: options.getKey,
      });
      buckets.set(digest, bucket);
    }
    return bucket;
  };
  return {
    /** The current account's bucket, resolving the session first. */
    current: async (): Promise<LocalCollection<T>> => forDigest(await resolveAccountDigest()),
    /** The bucket of the account the latest resolution found. */
    currentSync: (): LocalCollection<T> => forDigest(lastAccountDigest()),
    /** The bucket of one account, named by its digest (null: signed-out use). */
    forAccount: forDigest,
  };
};
