import {
  listCanonicalScenes,
  type CanonicalSceneListItem,
  type CanonicalSceneListOptions,
} from '../../platform/velvet/canonicalScenesSdk';

// Bloem: a scene list's windowed pages. The list's first page is read as a windowed page (offset 0), so it
// carries the snapshot the later pages are read under; its cursor still works for the ordinary grid.

/** The windowing options the generated SDK takes on top of a scene list's own. */
type WindowOptions = CanonicalSceneListOptions & { offset?: number; snapshot?: string };

/** A scene list's first-page options: a windowed page at offset 0 (the server answers with its snapshot). */
export const firstWindowPage = (options: CanonicalSceneListOptions): CanonicalSceneListOptions =>
  ({ ...options, offset: 0 }) as WindowOptions;

/** Reads the scenes at `offset` under the first page's snapshot. */
export const sceneWindowPage = (
  libraryId: string,
  query: string | undefined,
  options: CanonicalSceneListOptions,
  snapshot: string,
  offset: number,
  signal: AbortSignal
): Promise<CanonicalSceneListItem[]> =>
  listCanonicalScenes(libraryId, null, query, signal, {
    ...options,
    offset,
    snapshot,
  } as WindowOptions).then((page) => page.items);
