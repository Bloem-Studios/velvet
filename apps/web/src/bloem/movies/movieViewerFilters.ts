import {
  canonicalSceneBrowseRequest,
  type CanonicalSceneBrowseViewer,
} from '../../modules/browse/canonicalSceneBrowseQuery';
import type { CanonicalSceneListOptions } from '../../platform/velvet/canonicalScenesSdk';

// Bloem: the viewer's own content filters (content category, video type, blocked performers,
// studios, tags and scenes, watched scenes hidden) as upstream's Scenes page sends them. They come
// from upstream's canonicalSceneBrowseRequest with an empty address, so only the viewer's
// settings shape them; the Movies page adds its own search, sort and paging.

const VIEWER_FILTER_KEYS = [
  'category',
  'video',
  'excludeSceneId',
  'excludePerformerId',
  'excludeStudioId',
  'excludeTagId',
] as const;

export type MovieViewerFilters = Pick<
  CanonicalSceneListOptions,
  (typeof VIEWER_FILTER_KEYS)[number]
>;

export const movieViewerFilters = (
  viewer: Omit<CanonicalSceneBrowseViewer, 'isAdmin'>
): MovieViewerFilters => {
  const { sceneOptions } = canonicalSceneBrowseRequest({}, { ...viewer, isAdmin: false });
  const filters: Record<string, unknown> = {};
  for (const key of VIEWER_FILTER_KEYS) {
    if (sceneOptions[key] !== undefined) filters[key] = sceneOptions[key];
  }
  return filters as MovieViewerFilters;
};
