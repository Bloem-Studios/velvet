import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { queryClient } from '../platform/query/client';
import { listSceneSubtitles, subtitleKey } from '../platform/velvet/subtitlesApi';

// The same cache owns editor and playback tracks, including an already-open mini player.
export function useSceneSubtitleTracks(libraryId?: string, sceneId?: string) {
  const tracks = useQuery(
    {
      queryKey: subtitleKey(libraryId ?? '', sceneId ?? ''),
      queryFn: ({ signal }) => listSceneSubtitles(libraryId!, sceneId!, signal),
      enabled: Boolean(libraryId && sceneId),
    },
    queryClient
  );
  return useMemo(
    () =>
      (tracks.data ?? []).map((track) => ({
        src: track.url,
        label: track.label,
        language: track.language,
        kind: 'subtitles' as const,
        type: 'vtt' as const,
      })),
    [tracks.data]
  );
}
