import type {
  OperationalJob,
  OperationalJobEvent,
  OperationalJobPage,
  OperationalJobStatus,
} from './jobsApi';

export const ACTIVE_OPERATIONAL_JOB_STATUSES = new Set<OperationalJobStatus>([
  'queued',
  'running',
  'cancelling',
]);

export const mergeOperationalJobEvents = (
  existing: OperationalJobEvent[],
  incoming: OperationalJobEvent[]
): OperationalJobEvent[] => {
  const bySequence = new Map(existing.map((event) => [event.sequence, event]));
  incoming.forEach((event) => bySequence.set(event.sequence, event));
  return [...bySequence.values()].sort((left, right) => left.sequence - right.sequence);
};

export const applyOperationalJobEvent = (
  job: OperationalJob,
  event: OperationalJobEvent
): OperationalJob => ({
  ...job,
  status: event.status,
  progress: event.progress,
  completedAt: ACTIVE_OPERATIONAL_JOB_STATUSES.has(event.status)
    ? job.completedAt
    : event.createdAt,
  updatedAt: event.createdAt,
});

export const applyOperationalJobEventToPages = (
  pages: OperationalJobPage[],
  event: OperationalJobEvent
): OperationalJobPage[] =>
  pages.map((page) => ({
    ...page,
    items: page.items.map((job) =>
      job.id === event.jobId ? applyOperationalJobEvent(job, event) : job
    ),
  }));
