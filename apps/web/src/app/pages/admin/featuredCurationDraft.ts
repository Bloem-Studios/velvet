import type { FeaturedCategoryCuration } from '../../../platform/velvet/featuredCategoriesSdk';

// Edits to the featured-categories curation an administrator makes before saving.
// Pinned order is tile order; a tag is pinned, hidden, or neither, never both.

export const pinCategory = (
  draft: FeaturedCategoryCuration,
  tagId: string
): FeaturedCategoryCuration => ({
  ...draft,
  pinned: draft.pinned.includes(tagId) ? draft.pinned : [...draft.pinned, tagId],
  hidden: draft.hidden.filter((id) => id !== tagId),
});

export const hideCategory = (
  draft: FeaturedCategoryCuration,
  tagId: string
): FeaturedCategoryCuration => ({
  ...draft,
  pinned: draft.pinned.filter((id) => id !== tagId),
  hidden: draft.hidden.includes(tagId) ? draft.hidden : [...draft.hidden, tagId],
});

/** Returns the tag to the default rule: neither pinned nor hidden. */
export const releaseCategory = (
  draft: FeaturedCategoryCuration,
  tagId: string
): FeaturedCategoryCuration => ({
  ...draft,
  pinned: draft.pinned.filter((id) => id !== tagId),
  hidden: draft.hidden.filter((id) => id !== tagId),
});

/** Moves a pinned tag one place earlier (-1) or later (+1); the ends stay put. */
export const movePinnedCategory = (
  draft: FeaturedCategoryCuration,
  tagId: string,
  offset: -1 | 1
): FeaturedCategoryCuration => {
  const index = draft.pinned.indexOf(tagId);
  const target = index + offset;
  if (index < 0 || target < 0 || target >= draft.pinned.length) return draft;
  const pinned = [...draft.pinned];
  [pinned[index], pinned[target]] = [pinned[target], pinned[index]];
  return { ...draft, pinned };
};

// Core's bounds (FeaturedCategoryCuration in the API): the form checks the same ones before
// saving, so a refused save never surprises the administrator.
export const CURATION_BOUNDS = {
  minLimit: 1,
  maxLimit: 200,
  minOverlapPercent: 30,
  maxOverlapPercent: 100,
  maxHidden: 1000,
} as const;

export type CurationProblem =
  | { kind: 'limit' }
  | { kind: 'overlap' }
  | { kind: 'pins'; pins: number; limit: number }
  | { kind: 'hidden'; hidden: number };

/** The first problem that would make Core refuse the draft, or null. */
export const curationProblem = (draft: FeaturedCategoryCuration): CurationProblem | null => {
  if (
    !Number.isInteger(draft.limit) ||
    draft.limit < CURATION_BOUNDS.minLimit ||
    draft.limit > CURATION_BOUNDS.maxLimit
  )
    return { kind: 'limit' };
  const percent = Math.round(draft.overlapThreshold * 100);
  if (
    !Number.isFinite(draft.overlapThreshold) ||
    percent < CURATION_BOUNDS.minOverlapPercent ||
    percent > CURATION_BOUNDS.maxOverlapPercent
  )
    return { kind: 'overlap' };
  if (draft.pinned.length > draft.limit)
    return { kind: 'pins', pins: draft.pinned.length, limit: draft.limit };
  if (draft.hidden.length > CURATION_BOUNDS.maxHidden)
    return { kind: 'hidden', hidden: draft.hidden.length };
  return null;
};
