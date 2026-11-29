import { describe, expect, it } from 'vitest';

import {
  curationProblem,
  hideCategory,
  movePinnedCategory,
  pinCategory,
  releaseCategory,
} from '../featuredCurationDraft';

const base = { limit: 3, overlapThreshold: 0.7, pinned: [] as string[], hidden: [] as string[] };

describe('featured category curation draft', () => {
  it('pins in order, once, and a pin un-hides the tag', () => {
    let draft = hideCategory(base, 'c');
    draft = pinCategory(pinCategory(pinCategory(draft, 'a'), 'b'), 'a');
    draft = pinCategory(draft, 'c');
    expect(draft.pinned).toEqual(['a', 'b', 'c']);
    expect(draft.hidden).toEqual([]);
  });

  it('hiding unpins, and releasing returns the tag to the calculation', () => {
    let draft = pinCategory(base, 'a');
    draft = hideCategory(draft, 'a');
    expect(draft).toMatchObject({ pinned: [], hidden: ['a'] });
    expect(releaseCategory(draft, 'a')).toMatchObject({ pinned: [], hidden: [] });
  });

  it('reorders pins and keeps the ends in place', () => {
    const draft = { ...base, pinned: ['a', 'b', 'c'] };
    expect(movePinnedCategory(draft, 'c', -1).pinned).toEqual(['a', 'c', 'b']);
    expect(movePinnedCategory(draft, 'a', 1).pinned).toEqual(['b', 'a', 'c']);
    expect(movePinnedCategory(draft, 'a', -1)).toBe(draft);
    expect(movePinnedCategory(draft, 'c', 1)).toBe(draft);
    expect(movePinnedCategory(draft, 'missing', 1)).toBe(draft);
  });

  it('mirrors Core’s bounds', () => {
    expect(curationProblem(base)).toBeNull();
    expect(curationProblem({ ...base, limit: 0 })).toEqual({ kind: 'limit' });
    expect(curationProblem({ ...base, limit: 201 })).toEqual({ kind: 'limit' });
    expect(curationProblem({ ...base, limit: 2.5 })).toEqual({ kind: 'limit' });
    expect(curationProblem({ ...base, limit: 200 })).toBeNull();
    expect(curationProblem({ ...base, overlapThreshold: 0.29 })).toEqual({ kind: 'overlap' });
    expect(curationProblem({ ...base, overlapThreshold: 1.01 })).toEqual({ kind: 'overlap' });
    expect(curationProblem({ ...base, overlapThreshold: Number.NaN })).toEqual({ kind: 'overlap' });
    expect(curationProblem({ ...base, overlapThreshold: 0.3 })).toBeNull();
    expect(curationProblem({ ...base, overlapThreshold: 1 })).toBeNull();
    expect(curationProblem({ ...base, limit: 1, pinned: ['a', 'b'] })).toEqual({
      kind: 'pins',
      pins: 2,
      limit: 1,
    });
    expect(
      curationProblem({ ...base, hidden: Array.from({ length: 1001 }, (_, n) => `t${n}`) })
    ).toEqual({ kind: 'hidden', hidden: 1001 });
  });
});
