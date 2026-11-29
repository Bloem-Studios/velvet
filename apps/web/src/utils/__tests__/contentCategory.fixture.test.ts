// @vitest-environment node
import { describe, expect, it } from 'vitest';

import fixture from '../../platform/velvet/fixtures/content-category-cases.json';
import { nameMatchKey } from '../../platform/velvet/nameMatchKey';
import {
  contentCategoryTokens,
  decideContentCategories,
  GENDER_GROUPS,
  genderGroup,
  TAG_KEYWORDS,
  tagContentCategories,
} from '../contentCategory';

// Core's internal/contentcategory checks the same file (api/fixtures/content-category-cases.json,
// copied here by velvet-sdk:sync), and so do the native clients, so the browser's copy of the
// rule cannot drift from Core's.
describe('content category rule v2 shared with Core', () => {
  it('is the rule version Core runs', () => {
    expect(fixture.version).toBe('3');
  });

  it('holds the same keyword and gender lists as Core', () => {
    expect(TAG_KEYWORDS).toEqual(fixture.tagKeywords);
    expect(GENDER_GROUPS).toEqual(fixture.genderGroups);
  });

  // The browser normalises names with Core's match key, step for step, before splitting words.
  it.each(fixture.keys)("name $name has Core's match key $key", ({ name, key }) => {
    expect(nameMatchKey(name)).toBe(key);
  });

  it.each(fixture.tags)(
    "tag $name has Core's key $key and words $words",
    ({ name, key, words }) => {
      expect(nameMatchKey(name)).toBe(key);
      expect(contentCategoryTokens(name)).toEqual(words);
    }
  );

  it.each(fixture.tags)('tag $name names $categories', ({ name, categories }) => {
    expect(tagContentCategories(name)).toEqual(categories);
  });

  it.each(fixture.genders)('gender "$gender" is in group $group', ({ gender, group }) => {
    expect(genderGroup(gender)).toBe(group);
  });

  it.each(fixture.scenes)(
    '$name: $categories',
    ({ performers, tags, categories, mixed, fallback }) => {
      expect(decideContentCategories(performers, tags)).toEqual({ categories, mixed, fallback });
    }
  );
});
