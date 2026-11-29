import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import { defineAdminMutation } from './adminMutation';
import {
  loadLibraryProcessing,
  retryProcessingFailure,
  type ProcessingFailure,
} from './libraryProcessingApi';
import { ACTIVE_SUMMARY_POLL_INTERVAL_MS, pollingBackoff } from './polling';

export const libraryProcessingQuery = (libraryId: string) =>
  queryOptions({
    queryKey: queryKeys.libraryProcessing(libraryId),
    queryFn: ({ signal }) => loadLibraryProcessing(libraryId, signal),
    refetchInterval: (query) =>
      pollingBackoff(ACTIVE_SUMMARY_POLL_INTERVAL_MS, query.state.fetchFailureCount),
  });

export const retryProcessingFailureMutation = defineAdminMutation({
  mutationFn: ({ libraryId, failure }: { libraryId: string; failure: ProcessingFailure }) =>
    retryProcessingFailure(libraryId, failure),
  onSuccess: (client, _result, { libraryId }) => {
    void client.invalidateQueries({ queryKey: queryKeys.libraryProcessing(libraryId) });
  },
});
