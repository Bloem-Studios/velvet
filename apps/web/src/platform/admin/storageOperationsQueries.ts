import { infiniteQueryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import { defineAdminMutation } from './adminMutation';
import { listStorageFiles, runStorageAction, type StorageAction } from './storageOperationsApi';

export const storageFilesQuery = (libraryId: string) =>
  infiniteQueryOptions({
    queryKey: queryKeys.storageFiles(libraryId),
    queryFn: ({ signal, pageParam }) => listStorageFiles(libraryId, pageParam, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    enabled: Boolean(libraryId),
  });

export const runStorageActionMutation = defineAdminMutation({
  mutationFn: ({
    libraryId,
    locationId,
    action,
    targetRelativePath,
  }: {
    libraryId: string;
    locationId: string;
    action: StorageAction;
    /** Only for `move`. */
    targetRelativePath?: string;
  }) => runStorageAction(libraryId, locationId, action, targetRelativePath),
  onSuccess: (client, _operation, { libraryId }) => {
    void client.invalidateQueries({ queryKey: queryKeys.storageFiles(libraryId) });
  },
});
