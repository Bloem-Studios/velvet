import { VelvetSdkError } from '../../platform/velvet/sdkTransport';
import type { CanonicalContinuationItem } from './continuation';

export interface PlaylistContinuationSourceItem {
  sceneId: string;
}

export interface PlaylistContinuationItem extends CanonicalContinuationItem {
  sourceSceneId: string;
}

export const resolvePlaylistContinuationItems = async (
  items: PlaylistContinuationSourceItem[],
  resolveAlias: (namespace: string, externalId: string) => Promise<string>,
  batchSize = 8
): Promise<PlaylistContinuationItem[]> => {
  const resolved: PlaylistContinuationItem[] = [];
  for (let offset = 0; offset < items.length; offset += batchSize) {
    const batch = await Promise.all(
      items.slice(offset, offset + batchSize).map(async (item) => {
        try {
          return {
            sourceSceneId: item.sceneId,
            canonicalSceneId: await resolveAlias('stash', item.sceneId),
            availability: 'available' as const,
          };
        } catch (error) {
          return {
            sourceSceneId: item.sceneId,
            canonicalSceneId: item.sceneId,
            availability:
              error instanceof VelvetSdkError && error.code === 'scene_alias_not_found'
                ? ('deleted' as const)
                : ('unavailable' as const),
          };
        }
      })
    );
    resolved.push(...batch);
  }
  return resolved;
};
