import { infiniteQueryOptions, type QueryClient } from '@tanstack/react-query';
import {
  decideGpuQuarantine,
  listGpuQuarantine,
  type GpuQuarantineDecision,
  type ListGpuQuarantineData,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';
import { queryKeys } from '../query/keys';

/** The decisions the list can be narrowed to; undefined lists every file kept off the GPU. */
export type GpuQuarantineFilter = NonNullable<ListGpuQuarantineData['query']>['decision'];

/** Files per page, and per decision request (the server takes at most 100). */
export const GPU_QUARANTINE_PAGE = 100;
export const GPU_QUARANTINE_BATCH = 100;

/**
 * The GPU quarantine list: files a GPU stalled on, kept off every GPU until an
 * administrator decides. The server adds them; this list only reviews them. It is read a page
 * at a time with the server's cursor, optionally for one decision.
 */
export const gpuQuarantineQuery = (decision?: GpuQuarantineFilter) =>
  infiniteQueryOptions({
    queryKey: queryKeys.gpuQuarantine(decision),
    queryFn: ({ pageParam, signal }) =>
      callVelvetSdk(() =>
        listGpuQuarantine({
          query: { decision, cursor: pageParam || undefined, limit: GPU_QUARANTINE_PAGE },
          signal: compatibleVelvetSignal(signal),
          throwOnError: true,
        })
      ),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextCursor || undefined,
    refetchInterval: (query) => (query.state.fetchFailureCount ? 60_000 : 30_000),
    staleTime: 5_000,
  });

/** One batch that could not be saved: its files' positions in the selection, from 1. */
export interface GpuQuarantineBatchFailure {
  first: number;
  last: number;
}

export interface GpuQuarantineBatchResult {
  changed: string[];
  /** The files of the batches that failed, to keep selected for another try. */
  failed: string[];
  failures: GpuQuarantineBatchFailure[];
}

/**
 * Sends one decision for every file in blobIds, GPU_QUARANTINE_BATCH at a time and one batch
 * after another, telling onProgress how many files have been sent. A batch that fails is
 * reported and the rest still go, so nothing in a large selection is dropped silently.
 */
export const decideGpuQuarantineInBatches = async (
  decision: GpuQuarantineDecision['decision'],
  blobIds: readonly string[],
  onProgress?: (done: number, total: number) => void
): Promise<GpuQuarantineBatchResult> => {
  const result: GpuQuarantineBatchResult = { changed: [], failed: [], failures: [] };
  for (let start = 0; start < blobIds.length; start += GPU_QUARANTINE_BATCH) {
    const batch = blobIds.slice(start, start + GPU_QUARANTINE_BATCH);
    try {
      const saved = await callVelvetSdk(() =>
        decideGpuQuarantine({ body: { decision, blobIds: batch }, throwOnError: true })
      );
      result.changed.push(...saved.changed);
    } catch {
      result.failed.push(...batch);
      result.failures.push({ first: start + 1, last: start + batch.length });
    }
    onProgress?.(start + batch.length, blobIds.length);
  }
  return result;
};

/** After decisions, the list and the activity counts are read again. */
export const refreshAfterGpuQuarantineDecision = (client: QueryClient) =>
  Promise.all([
    client.invalidateQueries({ queryKey: queryKeys.gpuQuarantine() }),
    client.invalidateQueries({ queryKey: queryKeys.processingMonitor() }),
  ]);
