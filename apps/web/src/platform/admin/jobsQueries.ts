import { useEffect, useState } from 'react';
import {
  infiniteQueryOptions,
  queryOptions,
  useQuery,
  useQueryClient,
  type InfiniteData,
  type QueryClient,
  type UseQueryResult,
} from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import { defineAdminMutation } from './adminMutation';
import {
  cancelOperationalJob,
  getOperationalJob,
  listOperationalJobEvents,
  listOperationalJobs,
  type OperationalJob,
  type OperationalJobEvent,
  type OperationalJobEventPage,
  type OperationalJobPage,
  type OperationalJobStatus,
  type OperationalJobType,
} from './jobsApi';
import {
  ACTIVE_OPERATIONAL_JOB_STATUSES,
  applyOperationalJobEvent,
  applyOperationalJobEventToPages,
  mergeOperationalJobEvents,
} from './operationalJobEvents';
import {
  ACTIVE_EVENT_POLL_INTERVAL_MS,
  ACTIVE_SUMMARY_POLL_INTERVAL_MS,
  pollingBackoff,
} from './polling';

/** Paged job list; polls with backoff while any listed job is still active. */
export const operationalJobsQuery = (
  libraryId: string,
  status: OperationalJobStatus | '',
  type: OperationalJobType | ''
) =>
  infiniteQueryOptions({
    queryKey: queryKeys.operationalJobs(libraryId, status, type),
    queryFn: ({ signal, pageParam }) =>
      listOperationalJobs(libraryId, status, type, pageParam, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (page) => page.nextCursor,
    enabled: Boolean(libraryId),
    refetchInterval: (query) => {
      const pages = query.state.data?.pages ?? [];
      return pages.some((page) =>
        page.items.some((job) => ACTIVE_OPERATIONAL_JOB_STATUSES.has(job.status))
      )
        ? pollingBackoff(ACTIVE_SUMMARY_POLL_INTERVAL_MS, query.state.fetchFailureCount)
        : false;
    },
  });

export const operationalJobQuery = (libraryId: string, jobId: string) =>
  queryOptions({
    queryKey: queryKeys.operationalJob(libraryId, jobId),
    queryFn: ({ signal }) => getOperationalJob(libraryId, jobId, signal),
    enabled: Boolean(libraryId && jobId),
  });

/** Events after a sequence number; polls with backoff while the job is active. */
export const operationalJobEventsQuery = (
  libraryId: string,
  jobId: string,
  after: number,
  jobIsActive: boolean
) =>
  queryOptions({
    queryKey: queryKeys.operationalJobEvents(libraryId, jobId, after),
    queryFn: ({ signal }) => listOperationalJobEvents(libraryId, jobId, after, signal),
    enabled: Boolean(libraryId && jobId),
    refetchInterval: (query) =>
      jobIsActive
        ? pollingBackoff(ACTIVE_EVENT_POLL_INTERVAL_MS, query.state.fetchFailureCount)
        : false,
  });

/** Call after any write that queues, changes, or finishes an operational job. */
export const refreshOperationalJobs = (client: QueryClient): Promise<void> =>
  client.invalidateQueries({ queryKey: queryKeys.operationalJobsRoot() });

/**
 * Folds a job's newest event into the cached job and every cached job list, and refetches the
 * job once the event is terminal so the final summary comes from the server.
 */
export const applyOperationalJobEventToCache = (
  client: QueryClient,
  libraryId: string,
  event: OperationalJobEvent
): void => {
  const jobKey = queryKeys.operationalJob(libraryId, event.jobId);
  client.setQueryData<OperationalJob>(jobKey, (current) =>
    current ? applyOperationalJobEvent(current, event) : current
  );
  client.setQueriesData<InfiniteData<OperationalJobPage, string | null>>(
    { queryKey: queryKeys.operationalJobsRoot() },
    (current) =>
      current
        ? { ...current, pages: applyOperationalJobEventToPages(current.pages, event) }
        : current
  );
  if (!ACTIVE_OPERATIONAL_JOB_STATUSES.has(event.status)) {
    void client.invalidateQueries({ queryKey: jobKey, exact: true });
  }
};

export interface OperationalJobEventFeed {
  /** Every event seen for the job, in sequence order. */
  events: OperationalJobEvent[];
  query: UseQueryResult<OperationalJobEventPage>;
}

/**
 * Follows one job's events: reads only new events, keeps the accumulated list, and folds each
 * batch into the cached job and job lists. Starts over when the job changes.
 */
export function useOperationalJobEventFeed(
  libraryId: string,
  jobId: string,
  jobIsActive: boolean
): OperationalJobEventFeed {
  const client = useQueryClient();
  const [after, setAfter] = useState(0);
  const [events, setEvents] = useState<OperationalJobEvent[]>([]);
  useEffect(() => {
    setAfter(0);
    setEvents([]);
  }, [jobId]);
  const query = useQuery(operationalJobEventsQuery(libraryId, jobId, after, jobIsActive));
  useEffect(() => {
    if (!query.data?.items.length) return;
    const incoming = query.data.items;
    setEvents((current) => mergeOperationalJobEvents(current, incoming));
    setAfter(query.data.nextAfter);
    applyOperationalJobEventToCache(client, libraryId, incoming[incoming.length - 1]);
  }, [client, libraryId, query.data]);
  return { events, query };
}

export const cancelOperationalJobMutation = defineAdminMutation({
  mutationFn: (job: OperationalJob) => cancelOperationalJob(job.libraryId, job.id),
  onSuccess: async (client, job) => {
    client.setQueryData(queryKeys.operationalJob(job.libraryId, job.id), job);
    await refreshOperationalJobs(client);
  },
});
