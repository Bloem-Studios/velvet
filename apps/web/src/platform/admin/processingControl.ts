import { queryOptions } from '@tanstack/react-query';
import {
  getProcessingMonitor,
  updateProcessingPolicy,
  type ProcessingPolicyPatch,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';
import { queryKeys } from '../query/keys';
import { defineAdminMutation } from './adminMutation';

export const processingMonitorQuery = () =>
  queryOptions({
    queryKey: queryKeys.processingMonitor(),
    queryFn: ({ signal }) =>
      callVelvetSdk(() =>
        getProcessingMonitor({ signal: compatibleVelvetSignal(signal), throwOnError: true })
      ),
    refetchInterval: (query) => (query.state.fetchFailureCount ? 30_000 : 5_000),
    staleTime: 2_000,
  });

/**
 * Saves only the setting a control changed (PATCH), so two admin pages, or a page with a stale
 * snapshot, never undo each other's settings.
 */
export const processingPolicyPatchMutation = defineAdminMutation({
  mutationFn: (patch: ProcessingPolicyPatch) =>
    callVelvetSdk(() => updateProcessingPolicy({ body: patch, throwOnError: true })),
  onSuccess: (client, data) => {
    client.setQueryData(queryKeys.processingMonitor(), data);
  },
});
