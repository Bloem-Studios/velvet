// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  DEFAULT_EXCLUDED_ENTITIES,
  addExcludedEntity,
  filterScenesByExcludedEntities,
  normalizeExcludedEntities,
  removeExcludedEntity,
} from './entityExclusions';

describe('entityExclusions', () => {
  it('adds and removes studios, performers, and tags without duplicating entries', () => {
    const withStudio = addExcludedEntity(DEFAULT_EXCLUDED_ENTITIES, 'studios', {
      id: 'studio-1',
      name: 'Studio One',
    });
    const withPerformer = addExcludedEntity(withStudio, 'performers', {
      id: 'performer-1',
      name: 'Performer One',
    });
    const withTag = addExcludedEntity(withPerformer, 'tags', {
      id: 'tag-1',
      name: 'Tag One',
    });
    const duplicateTag = addExcludedEntity(withTag, 'tags', {
      id: 'tag-1',
      name: 'Renamed Tag',
    });

    expect(duplicateTag).toEqual({
      scenes: [],
      studios: [{ id: 'studio-1', name: 'Studio One' }],
      performers: [{ id: 'performer-1', name: 'Performer One' }],
      tags: [{ id: 'tag-1', name: 'Tag One' }],
    });

    expect(removeExcludedEntity(duplicateTag, 'performers', 'performer-1')).toEqual({
      studios: [{ id: 'studio-1', name: 'Studio One' }],
      performers: [],
      tags: [{ id: 'tag-1', name: 'Tag One' }],
      scenes: [],
    });
  });

  it('normalizes persisted values and drops invalid entity rows', () => {
    expect(
      normalizeExcludedEntities({
        studios: [{ id: 'studio-1', name: 'Studio One' }, { id: 'missing-name' }],
        performers: [{ id: 'performer-1', name: 'Performer One' }],
        tags: 'not-array',
      })
    ).toEqual({
      studios: [{ id: 'studio-1', name: 'Studio One' }],
      performers: [{ id: 'performer-1', name: 'Performer One' }],
      tags: [],
      scenes: [],
    });
  });

  it('filters scenes that match excluded scenes, studios, performers, or tags', () => {
    const scenes = [
      { id: 'scene-match', title: 'Scene Match' },
      { id: 'studio-match', title: 'Studio', studio: { id: 'studio-1', name: 'Studio One' } },
      {
        id: 'performer-match',
        title: 'Performer',
        performers: [{ id: 'performer-1', name: 'Performer One' }],
      },
      { id: 'tag-match', title: 'Tag', tags: [{ id: 'tag-1', name: 'Tag One' }] },
      {
        id: 'visible',
        title: 'Visible',
        studio: { id: 'studio-2', name: 'Studio Two' },
        performers: [{ id: 'performer-2', name: 'Performer Two' }],
        tags: [{ id: 'tag-2', name: 'Tag Two' }],
      },
    ];

    expect(
      filterScenesByExcludedEntities(scenes, {
        scenes: [{ id: 'scene-match', name: 'Scene Match' }],
        studios: [{ id: 'studio-1', name: 'Studio One' }],
        performers: [{ id: 'performer-1', name: 'Performer One' }],
        tags: [{ id: 'tag-1', name: 'Tag One' }],
      }).map((scene) => scene.id)
    ).toEqual(['visible']);
  });
});
