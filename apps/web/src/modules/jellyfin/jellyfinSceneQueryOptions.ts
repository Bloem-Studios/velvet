import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../../platform/query/keys';

export interface JellyfinScene {
  Id: string;
  Name: string;
  Overview?: string;
  RunTimeTicks?: number;
  PremiereDate?: string;
  UserData?: {
    PlaybackPositionTicks?: number;
    Played?: boolean;
  };
  ImageTags?: {
    Primary?: string;
    Backdrop?: string;
  };
  Studios?: Array<{ Name: string; Id: string }>;
  People?: Array<{ Name: string; Id: string; Role?: string; Type?: string }>;
  Tags?: string[];
}

export interface JellyfinRelatedScene {
  Id: string;
  Name: string;
  RunTimeTicks?: number;
  ImageTags?: { Primary?: string };
  UserData?: {
    PlaybackPositionTicks?: number;
    Played?: boolean;
  };
}

interface JellyfinItemsResponse {
  Items?: JellyfinRelatedScene[];
}

interface JellyfinSceneQueryInput {
  sceneId: string;
  userId: string;
  accessToken: string | null;
}

interface JellyfinRelatedScenesQueryInput extends JellyfinSceneQueryInput {
  isReady: boolean;
  studioId: string | null;
}

const getJellyfinHeaders = (accessToken: string | null): Record<string, string> => ({
  'Content-Type': 'application/json',
  ...(accessToken ? { 'X-Emby-Token': accessToken } : {}),
});

const ensureSuccessfulResponse = (response: Response, label: string): Response => {
  if (!response.ok) throw new Error(`Failed to fetch ${label}`);
  return response;
};

export const jellyfinSceneQueryOptions = ({
  sceneId,
  userId,
  accessToken,
}: JellyfinSceneQueryInput) =>
  queryOptions({
    queryKey: queryKeys.jellyfinScene({ sceneId, userId }),
    queryFn: async ({ signal }): Promise<JellyfinScene> => {
      const response = await fetch(`/jellyfin/Users/${userId}/Items/${sceneId}`, {
        headers: getJellyfinHeaders(accessToken),
        signal,
      });
      return (await ensureSuccessfulResponse(response, 'scene').json()) as JellyfinScene;
    },
    enabled: Boolean(sceneId),
    retry: false,
  });

export const jellyfinRelatedScenesQueryOptions = ({
  sceneId,
  isReady,
  studioId,
  userId,
  accessToken,
}: JellyfinRelatedScenesQueryInput) =>
  queryOptions({
    queryKey: queryKeys.jellyfinRelatedScenes({ sceneId, studioId, userId }),
    queryFn: async ({ signal }): Promise<JellyfinRelatedScene[]> => {
      const search = new URLSearchParams({
        IncludeItemTypes: 'Video',
        Limit: '10',
        SortBy: 'Random',
      });
      if (studioId) search.set('StudioIds', studioId);

      const response = await fetch(`/jellyfin/Users/${userId}/Items?${search.toString()}`, {
        headers: getJellyfinHeaders(accessToken),
        signal,
      });
      const data = (await ensureSuccessfulResponse(
        response,
        'related scenes'
      ).json()) as JellyfinItemsResponse;
      return (data.Items || []).filter((item) => item.Id !== sceneId).slice(0, 6);
    },
    enabled: isReady && Boolean(sceneId),
    retry: false,
  });
