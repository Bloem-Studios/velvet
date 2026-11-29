import { accountStorageKey, ensureBucketCurrent, type AccountBucket } from './accountBuckets';
// Ephemeral browser-only visibility, distinct from served cards and measured watching.
const KEY = 'velvet.recommendationExposure.v1';
const MAX = 1000;
const TTL = 2 * 60 * 60 * 1000;
export const RECOMMENDATION_EXPOSURE_TTL_MS = TTL;
export const RECOMMENDATION_EXPOSURE_MAX_ENTRIES = MAX;
export const exposureStorageKey = () => accountStorageKey(KEY);
/** The entries still in force at `now`: seen in the last two hours, newest 1,000 kept. */
export function liveRecommendationExposure(
  value: Readonly<Record<string, unknown>>,
  now: number
): Record<string, number> {
  return Object.fromEntries(
    Object.entries(value)
      .filter(
        (entry): entry is [string, number] =>
          entry[0].length <= 150 &&
          typeof entry[1] === 'number' &&
          entry[1] <= now &&
          now - entry[1] < TTL
      )
      .slice(-MAX)
  );
}
export function readRecommendationExposure(key = exposureStorageKey()): Record<string, number> {
  try {
    const raw = sessionStorage.getItem(key);
    if (!raw || raw.length > 160 * 1024) return {};
    const value: unknown = JSON.parse(raw);
    if (!value || typeof value !== 'object' || Array.isArray(value)) return {};
    return liveRecommendationExposure(value as Record<string, unknown>, Date.now());
  } catch {
    return {};
  }
}
export function markRecommendationVisible(libraryId: string, sceneId: string, key: string): void {
  if (key !== exposureStorageKey()) return;
  try {
    const rows = readRecommendationExposure(key);
    delete rows[`${libraryId}:${sceneId}`];
    rows[`${libraryId}:${sceneId}`] = Date.now();
    sessionStorage.setItem(
      key,
      JSON.stringify(Object.fromEntries(Object.entries(rows).slice(-MAX)))
    );
  } catch {
    /* Ephemeral repeat control is optional when browser storage is unavailable. */
  }
}
/** Removes one account's exposure record: the bucket it names, while that account is still the
 * current one (AccountChangedError otherwise, removing nothing). */
export function clearRecommendationExposure(bucket: AccountBucket): void {
  ensureBucketCurrent(bucket);
  sessionStorage.removeItem(accountStorageKey(KEY, bucket.digest));
}
