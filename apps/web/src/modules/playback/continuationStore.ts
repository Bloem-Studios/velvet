import {
  resolveCanonicalContinuation,
  type CanonicalContinuationItem,
  type ContinuationResult,
} from './continuation';

const STORAGE_KEY = 'velvet.playback.continuation.v1';
const MAX_ITEMS = 1_000;

export const saveCanonicalContinuation = (
  items: CanonicalContinuationItem[],
  currentCanonicalSceneId: string
): void => {
  try {
    void currentCanonicalSceneId;
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify({ items: items.slice(0, MAX_ITEMS) }));
  } catch {
    console.warn('Playback continuation could not be saved.');
  }
};

const readCanonicalContinuation = (): CanonicalContinuationItem[] => {
  try {
    const value = JSON.parse(sessionStorage.getItem(STORAGE_KEY) || 'null') as unknown;
    if (!value || typeof value !== 'object' || !('items' in value) || !Array.isArray(value.items)) {
      return [];
    }
    return value.items.slice(0, MAX_ITEMS).flatMap((item) => {
      if (!item || typeof item !== 'object') return [];
      const candidate = item as Record<string, unknown>;
      if (
        typeof candidate.canonicalSceneId !== 'string' ||
        !['available', 'unavailable', 'deleted'].includes(String(candidate.availability))
      ) {
        return [];
      }
      return [candidate as unknown as CanonicalContinuationItem];
    });
  } catch {
    return [];
  }
};

export const resolveSavedCanonicalContinuation = (
  currentCanonicalSceneId: string,
  direction: 'next' | 'previous'
): ContinuationResult =>
  resolveCanonicalContinuation(readCanonicalContinuation(), currentCanonicalSceneId, direction);
