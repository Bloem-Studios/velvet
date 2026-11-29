import { useEffect, useRef } from 'react';
import { useQuery } from '@tanstack/react-query';

import {
  getCanonicalScene,
  resolveCanonicalSceneAlias,
} from '../platform/velvet/canonicalScenesSdk';
import { queryKeys } from '../platform/query/keys';

const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
interface ArtworkState {
  status: string;
  url: string;
}

export const CANONICAL_ARTWORK_MAX_POLLS = 120;

export function shouldPollCanonicalSceneArtwork(
  status: string | undefined,
  attempts: number
): boolean {
  return (status === 'pending' || status === 'running') && attempts < CANONICAL_ARTWORK_MAX_POLLS;
}

export function useCanonicalSceneArtwork(sceneId?: string): string {
  const attempts = useRef(0);
  useEffect(() => {
    attempts.current = 0;
  }, [sceneId]);

  const query = useQuery<ArtworkState>({
    queryKey: queryKeys.canonicalSceneArtwork(sceneId),
    enabled: Boolean(sceneId),
    staleTime: 5 * 60_000,
    refetchInterval: (query) => {
      const status = query.state.data?.status;
      return shouldPollCanonicalSceneArtwork(status, attempts.current) ? 1_000 : false;
    },
    retry: false,
    queryFn: async ({ signal }) => {
      if (!sceneId) return { status: 'missing', url: '' };
      const canonicalSceneId = UUID_PATTERN.test(sceneId)
        ? sceneId
        : await resolveCanonicalSceneAlias('stash', sceneId, signal);
      const scene = await getCanonicalScene(canonicalSceneId, signal);
      attempts.current += 1;
      return { status: scene.artworkState, url: scene.artworkUrl || '' };
    },
  });
  return query.data?.url || '';
}
