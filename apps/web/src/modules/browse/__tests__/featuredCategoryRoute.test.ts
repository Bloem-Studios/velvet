import { describe, expect, it } from 'vitest';

import { canonicalSceneBrowseRequest } from '../canonicalSceneBrowseQuery';

const viewer = { isAdmin: false, vrFilter: 'all' as const };
const doggy = '00000000-0000-4000-8000-0000000000d1';

// A featured category's tile opens Scenes with `featuredCategory`: Core reads every member of the
// stored family, however many, while `tags` still requires each tag.
describe('scenes filtered by a featured family', () => {
  it('sends featuredCategory to Core', () => {
    const request = canonicalSceneBrowseRequest({ featuredCategory: ` ${doggy} ` }, viewer);
    expect(request.route.featuredCategory).toBe(doggy);
    expect(request.sceneOptions.featuredCategory).toBe(doggy);
    expect(request.sceneOptions.tagId).toEqual([]);
    expect(request.hasLegacyEntityFilter).toBe(false);
  });

  it('sends no featuredCategory without one', () => {
    const request = canonicalSceneBrowseRequest({ tags: doggy }, viewer);
    expect(request.sceneOptions).not.toHaveProperty('featuredCategory');
    expect(request.sceneOptions.tagId).toEqual([doggy]);
  });
});
