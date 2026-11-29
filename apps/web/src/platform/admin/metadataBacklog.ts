import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import {
  getMetadataProviderBacklog,
  type MetadataProviderBacklog,
  type MetadataProviderBacklogItem,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type { MetadataProviderBacklog, MetadataProviderBacklogItem };

/** Each provider's lookup backlog in one library, refreshed while the page is open. */
export const metadataProviderBacklogQuery = (libraryId: string) =>
  queryOptions({
    queryKey: queryKeys.metadataProviderBacklog(libraryId),
    queryFn: ({ signal }) =>
      callVelvetSdk(() =>
        getMetadataProviderBacklog({
          path: { libraryId },
          signal: compatibleVelvetSignal(signal),
          throwOnError: true,
        })
      ),
    enabled: Boolean(libraryId),
    refetchInterval: 60_000,
    staleTime: 30_000,
  });
