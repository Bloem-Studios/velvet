export type ContinuationAvailability = 'available' | 'unavailable' | 'deleted';

export interface CanonicalContinuationItem {
  canonicalSceneId: string;
  availability: ContinuationAvailability;
}

export interface ContinuationResult {
  kind: 'ready' | 'end';
  canonicalSceneId?: string;
  skipped: Array<{
    canonicalSceneId: string;
    availability: Exclude<ContinuationAvailability, 'available'>;
  }>;
}

export const resolveCanonicalContinuation = (
  items: CanonicalContinuationItem[],
  currentCanonicalSceneId: string,
  direction: 'next' | 'previous'
): ContinuationResult => {
  const current = items.findIndex((item) => item.canonicalSceneId === currentCanonicalSceneId);
  if (current < 0) return { kind: 'end', skipped: [] };
  const step = direction === 'next' ? 1 : -1;
  const skipped: ContinuationResult['skipped'] = [];
  for (let index = current + step; index >= 0 && index < items.length; index += step) {
    const item = items[index];
    if (item.availability === 'available') {
      return { kind: 'ready', canonicalSceneId: item.canonicalSceneId, skipped };
    }
    skipped.push({ canonicalSceneId: item.canonicalSceneId, availability: item.availability });
  }
  return { kind: 'end', skipped };
};
