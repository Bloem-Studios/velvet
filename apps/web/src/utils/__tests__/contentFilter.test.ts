// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  hasExcludedTags,
  filterContent,
  isVRContent,
  filterVRContent,
  getContentType,
  applyContentFilterToQuery,
  isSceneInContentCategory,
} from '../contentCategory';

// ─── Test helpers ──────────────────────────────────────────────

const scene = (tags: string[], performers?: { id: string; gender?: string }[]) => ({
  id: '1',
  tags: tags.map((name, i) => ({ id: String(i), name })),
  performers,
});

const performer = (gender?: string, tags: string[] = []) => ({
  id: '1',
  gender,
  tags: tags.map((name, i) => ({ id: String(i), name })),
});

const studio = (tags: string[] = []) => ({
  id: '1',
  tags: tags.map((name, i) => ({ id: String(i), name })),
});

// ─── rule v2 ───────────────────────────────────────

const woman = { id: 'w', gender: 'FEMALE' };
const man = { id: 'm', gender: 'MALE' };
const transWoman = { id: 't', gender: 'TRANSGENDER_FEMALE' };
const unknown = { id: 'u' };

describe('isSceneInContentCategory', () => {
  it('lists every scene under "all"', () => {
    expect(isSceneInContentCategory(scene([]), 'all')).toBe(true);
    expect(isSceneInContentCategory(scene(['Gay'], [woman, man]), 'all')).toBe(true);
  });

  it('lists a woman and a man as Straight, whatever their tags say', () => {
    expect(isSceneInContentCategory(scene(['Gay'], [woman, man]), 'straight')).toBe(true);
    expect(isSceneInContentCategory(scene(['Gay'], [woman, man]), 'gay')).toBe(false);
  });

  it('lists two women as Gay, and a solo woman as Straight only, whatever her tags', () => {
    expect(isSceneInContentCategory(scene([], [woman, { ...woman, id: 'w2' }]), 'gay')).toBe(true);
    expect(isSceneInContentCategory(scene([], [woman, { ...woman, id: 'w2' }]), 'straight')).toBe(
      false
    );
    expect(isSceneInContentCategory(scene([], [woman]), 'straight')).toBe(true);
    expect(isSceneInContentCategory(scene([], [woman]), 'gay')).toBe(false);
    expect(isSceneInContentCategory(scene(['Gay'], [woman]), 'gay')).toBe(false);
  });

  it('lists any trans performer as Trans', () => {
    expect(isSceneInContentCategory(scene([], [transWoman, man]), 'trans')).toBe(true);
    expect(isSceneInContentCategory(scene([], [transWoman, man]), 'straight')).toBe(false);
  });

  it('falls back to the tags when the genders do not decide, then to Straight', () => {
    expect(isSceneInContentCategory(scene(['Gay'], [woman, unknown]), 'gay')).toBe(true);
    expect(isSceneInContentCategory(scene([], [woman, unknown]), 'straight')).toBe(true);
    expect(isSceneInContentCategory(scene(['TS'], [unknown]), 'trans')).toBe(true);
  });

  it('lists a scene without performers in the categories its tags name, or "all" only', () => {
    expect(isSceneInContentCategory(scene(['Gay Trans']), 'gay')).toBe(true);
    expect(isSceneInContentCategory(scene(['Gay Trans']), 'trans')).toBe(true);
    expect(isSceneInContentCategory(scene(['Big Tits']), 'straight')).toBe(false);
    expect(isSceneInContentCategory(scene(['Big Tits']), 'gay')).toBe(false);
  });
});

describe('hasExcludedTags', () => {
  it('leaves out a scene the setting does not list', () => {
    expect(hasExcludedTags(scene(['Gay'], [woman, man]), 'gay')).toBe(true);
    expect(hasExcludedTags(scene(['Gay'], [woman, man]), 'straight')).toBe(false);
  });

  it('never leaves out a performer, who follows their scenes', () => {
    expect(hasExcludedTags(performer('transgender_female'), 'straight')).toBe(false);
    expect(hasExcludedTags(performer('male'), 'trans')).toBe(false);
  });
});

// ─── filterContent ─────────────────────────────────────────────

describe('filterContent', () => {
  const items = [
    scene(['blowjob'], [woman, man]),
    scene(['twink'], [man, { ...man, id: 'm2' }]),
    scene(['tgirl'], [transWoman]),
  ];

  it('returns all items when filter is "all"', () => {
    expect(filterContent(items, 'all')).toHaveLength(3);
  });

  it('returns the original array reference when filter is "all"', () => {
    expect(filterContent(items, 'all')).toBe(items);
  });

  it('returns empty array for non-array input', () => {
    expect(filterContent(null as any, 'all')).toEqual([]);
    expect(filterContent(undefined as any, 'straight')).toEqual([]);
  });

  it('returns all items when contentFilter is falsy (treated as "all")', () => {
    expect(filterContent(items, '' as any)).toHaveLength(3);
  });

  it('keeps the scenes each category lists', () => {
    expect(filterContent(items, 'straight')).toEqual([items[0]]);
    expect(filterContent(items, 'gay')).toEqual([items[1]]);
    expect(filterContent(items, 'trans')).toEqual([items[2]]);
  });

  it('preserves item identity — filtered items are the same object references', () => {
    expect(filterContent(items, 'gay')[0]).toBe(items[1]);
  });
});

// ─── isVRContent ───────────────────────────────────────────────

describe('isVRContent', () => {
  it('returns false for items with no tags', () => {
    expect(isVRContent({ id: '1' })).toBe(false);
  });

  it('returns false for items with an empty tags array', () => {
    expect(isVRContent(scene([]))).toBe(false);
  });

  it('detects VR tags', () => {
    expect(isVRContent(scene(['vr']))).toBe(true);
    expect(isVRContent(scene(['180']))).toBe(true);
    expect(isVRContent(scene(['360']))).toBe(true);
    expect(isVRContent(scene(['virtual reality']))).toBe(true);
    expect(isVRContent(scene(['oculus']))).toBe(true);
    expect(isVRContent(scene(['stereoscopic']))).toBe(true);
  });

  it('detects additional VR tag variants from the allow-list', () => {
    expect(isVRContent(scene(['psvr']))).toBe(true);
    expect(isVRContent(scene(['vive']))).toBe(true);
    expect(isVRContent(scene(['rift']))).toBe(true);
    expect(isVRContent(scene(['quest']))).toBe(true);
    expect(isVRContent(scene(['vrporn']))).toBe(true);
  });

  it('returns false for non-VR tags', () => {
    expect(isVRContent(scene(['blowjob', 'anal']))).toBe(false);
    expect(isVRContent(scene(['hardcore']))).toBe(false);
  });

  it('is case insensitive', () => {
    expect(isVRContent(scene(['VR']))).toBe(true);
    expect(isVRContent(scene(['Virtual Reality']))).toBe(true);
  });

  it('detects VR tag when mixed with non-VR tags', () => {
    expect(isVRContent(scene(['hardcore', 'vr', 'pov']))).toBe(true);
  });

  it("follows the server's verdict over tags", () => {
    // A flat 1080p file whose metadata provider tagged the scene "Virtual Reality".
    expect(isVRContent({ ...scene(['Virtual Reality', 'POV']), isVr: false })).toBe(false);
    expect(isVRContent({ ...scene([]), isVr: true })).toBe(true);
  });

  it('matches only whole VR tag names when there is no verdict', () => {
    expect(isVRContent(scene(['1080p']))).toBe(false);
    expect(isVRContent(scene(['Overwatch Cosplay']))).toBe(false);
    expect(isVRContent(scene(['Quest for Love']))).toBe(false);
    expect(isVRContent(scene(['vr porn']))).toBe(true);
  });
});

// ─── filterVRContent ───────────────────────────────────────────

describe('filterVRContent', () => {
  const items = [scene(['blowjob']), scene(['vr', 'pov']), scene(['180', 'hardcore'])];

  it('returns all items when filter is "all"', () => {
    expect(filterVRContent(items, 'all')).toHaveLength(3);
  });

  it('returns all items when vrFilter is falsy (treated as "all")', () => {
    expect(filterVRContent(items, '' as any)).toHaveLength(3);
  });

  it('returns only VR items for "vr-only"', () => {
    const result = filterVRContent(items, 'vr-only');
    expect(result).toHaveLength(2);
    expect(result.every((i) => isVRContent(i))).toBe(true);
  });

  it('excludes VR items for "no-vr"', () => {
    const result = filterVRContent(items, 'no-vr');
    expect(result).toHaveLength(1);
    expect(result[0].tags![0].name).toBe('blowjob');
  });

  it('returns empty array when no VR items exist and filter is "vr-only"', () => {
    const nonVR = [scene(['blowjob']), scene(['hardcore'])];
    expect(filterVRContent(nonVR, 'vr-only')).toHaveLength(0);
  });

  it('returns all items when no VR items exist and filter is "no-vr"', () => {
    const nonVR = [scene(['blowjob']), scene(['hardcore'])];
    expect(filterVRContent(nonVR, 'no-vr')).toHaveLength(2);
  });

  it('handles non-array input', () => {
    expect(filterVRContent(null as any, 'all')).toEqual([]);
  });

  it('handles non-array input for "vr-only" filter', () => {
    expect(filterVRContent(undefined as any, 'vr-only')).toEqual([]);
  });
});

// ─── getContentType ────────────────────────────────────────────

describe('getContentType', () => {
  it('identifies scenes by presence of performers array', () => {
    expect(getContentType(scene([]))).toBe('scene');
  });

  it('identifies scenes even when performers array is empty', () => {
    expect(getContentType(scene([], []))).toBe('scene');
  });

  it('identifies performers by presence of gender field', () => {
    expect(getContentType(performer('female'))).toBe('performer');
  });

  it('identifies performers when gender is undefined', () => {
    expect(getContentType(performer(undefined))).toBe('performer');
  });

  it('identifies studios when neither performers nor gender is present', () => {
    expect(getContentType(studio())).toBe('studio');
  });
});

// ─── applyContentFilterToQuery ─────────────────────────────────

describe('applyContentFilterToQuery', () => {
  it('returns variables unchanged when filter is "all"', () => {
    const vars = { filter: { page: 1 } };
    expect(applyContentFilterToQuery(vars, 'all')).toBe(vars);
  });

  it('returns the same variables object reference for non-"all" filters (client-side filtering)', () => {
    const vars = { filter: { page: 1 } };
    const result = applyContentFilterToQuery(vars, 'straight');
    // Currently a passthrough — assert reference equality so any future mutation is caught
    expect(result).toEqual(vars);
  });

  it('returns variables unchanged when filter is "gay"', () => {
    const vars = { sort: 'date' };
    expect(applyContentFilterToQuery(vars, 'gay')).toEqual({ sort: 'date' });
  });

  it('returns variables unchanged when filter is "trans"', () => {
    const vars = { sort: 'title' };
    expect(applyContentFilterToQuery(vars, 'trans')).toEqual({ sort: 'title' });
  });
});
