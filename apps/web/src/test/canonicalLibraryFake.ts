import type {
  CanonicalSceneListItem,
  CanonicalSceneListOptions,
  CanonicalScenePage,
  VelvetLibrary,
} from '../platform/velvet/canonicalScenesSdk';

// An in-memory stand-in for the canonical scene list endpoint. It honours the server's
// library, cursor, limit, performer, studio, and tag filters, so tests can put a scene far past
// the first page of a large library and check that a screen still finds it.

export interface FakeSceneSpec {
  performerIds?: string[];
  studioId?: string;
  tagIds?: string[];
}

export interface CanonicalLibraryFake {
  libraries: VelvetLibrary[];
  listVelvetLibraries: () => Promise<VelvetLibrary[]>;
  listCanonicalScenes: (
    libraryId: string,
    cursor?: string | null,
    query?: string,
    signal?: AbortSignal,
    options?: CanonicalSceneListOptions
  ) => Promise<CanonicalScenePage>;
}

export const fakeSceneId = (index: number) => `scene-${String(index).padStart(3, '0')}`;

const sceneItem = (libraryId: string, index: number, spec: FakeSceneSpec) =>
  ({
    id: fakeSceneId(index),
    libraryId,
    title: `Scene ${String(index).padStart(3, '0')}`,
    description: '',
    // Newest first: scene-000 is the most recently created.
    createdAt: new Date(Date.UTC(2026, 0, 1) - index * 60_000).toISOString(),
    updatedAt: new Date(Date.UTC(2026, 0, 1) - index * 60_000).toISOString(),
    studios: spec.studioId ? [{ id: spec.studioId, name: `Studio ${spec.studioId}` }] : [],
    performers: (spec.performerIds ?? []).map((id) => ({ id, name: `Performer ${id}` })),
    tags: (spec.tagIds ?? []).map((id) => ({ id, name: `Tag ${id}` })),
    durationMs: 60_000,
    width: 1920,
    height: 1080,
    artworkState: 'missing',
    artworkUrl: '',
    isVr: false,
    interactive: false,
  }) as unknown as CanonicalSceneListItem;

/** Builds one library (`lib-1`, the default) of `count` scenes, plus an empty `lib-2`. */
export const createCanonicalLibraryFake = (
  count: number,
  specFor: (index: number) => FakeSceneSpec = () => ({})
): CanonicalLibraryFake => {
  const libraries = [
    { id: 'lib-1', name: 'Main' },
    { id: 'lib-2', name: 'Other' },
  ] as unknown as VelvetLibrary[];
  const scenes = Array.from({ length: count }, (_, index) =>
    sceneItem('lib-1', index, specFor(index))
  );

  return {
    libraries,
    listVelvetLibraries: async () => libraries,
    listCanonicalScenes: async (libraryId, cursor, _query, _signal, options = {}) => {
      const performerIds = options.performerId ?? [];
      const studioIds = options.studioId ?? [];
      const tagIds = options.tagId ?? [];
      const matching = (libraryId === 'lib-1' ? scenes : []).filter(
        (scene) =>
          (performerIds.length === 0 ||
            scene.performers.some((performer) => performerIds.includes(performer.id))) &&
          (studioIds.length === 0 ||
            scene.studios.some((studio) => studioIds.includes(studio.id))) &&
          (tagIds.length === 0 || scene.tags.some((tag) => tagIds.includes(tag.id)))
      );
      const ordered = options.direction === 'asc' ? [...matching].reverse() : matching;
      const limit = options.limit ?? 100;
      const start = cursor ? Number.parseInt(cursor, 10) : 0;
      const end = start + limit;
      return {
        items: ordered.slice(start, end),
        total: ordered.length,
        nextCursor: end < ordered.length ? String(end) : null,
      } as unknown as CanonicalScenePage;
    },
  };
};
