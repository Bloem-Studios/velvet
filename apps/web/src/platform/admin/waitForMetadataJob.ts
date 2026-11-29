import { t } from '@lingui/core/macro';
import { getOperationalJob, type OperationalJob } from './jobsApi';
import { VelvetSdkError } from '../velvet/sdkTransport';

/**
 * A terminal durable-job failure, distinct from a temporary status-read failure. It carries the
 * job's error code and ID, so a caller can say why and link to it.
 */
export class MetadataJobFailure extends Error {
  readonly code: string;
  readonly jobId: string;

  constructor(message: string, code = '', jobId = '') {
    super(message);
    this.code = code;
    this.jobId = jobId;
  }
}

// Status reads start at half a second and back off to five, so a long queue wait stays far under
// the gateway's per-address request budget, even with every provider of an entity polled at once.
const FIRST_POLL_MS = 500;
const LONGEST_POLL_MS = 5_000;

/**
 * A status read that failed for a reason that passes: throttling (429), a server or gateway error
 * (5xx) or a dropped connection. The job itself is unaffected, so polling continues.
 */
const temporaryReadFailure = (error: unknown): boolean =>
  (error instanceof VelvetSdkError &&
    (error.status === undefined || error.status === 429 || error.status >= 500)) ||
  error instanceof TypeError;

export const METADATA_JOB_TIMEOUT_MS = 30 * 60 * 1000;

export const wait = (milliseconds: number, signal?: AbortSignal): Promise<void> => {
  if (signal?.aborted) {
    return Promise.reject(signal.reason ?? new DOMException('Aborted', 'AbortError'));
  }
  return new Promise((resolve, reject) => {
    const handleAbort = () => {
      globalThis.clearTimeout(timeoutId);
      reject(signal?.reason ?? new DOMException('Aborted', 'AbortError'));
    };
    const timeoutId = globalThis.setTimeout(() => {
      signal?.removeEventListener('abort', handleAbort);
      resolve();
    }, milliseconds);
    signal?.addEventListener('abort', handleAbort, { once: true });
  });
};

export const waitForMetadataJob = async (
  libraryId: string,
  jobId: string,
  signal?: AbortSignal,
  timeoutMs = METADATA_JOB_TIMEOUT_MS
): Promise<OperationalJob> => {
  const deadline = Date.now() + timeoutMs;
  let interval = FIRST_POLL_MS;
  for (;;) {
    signal?.throwIfAborted();
    let job: OperationalJob | null = null;
    let pause = interval;
    try {
      job = await getOperationalJob(libraryId, jobId, signal);
    } catch (error) {
      signal?.throwIfAborted();
      if (!temporaryReadFailure(error)) throw error;
      // Wait as long as the server asks before reading again.
      if (error instanceof VelvetSdkError && error.retryAfterMs)
        pause = Math.max(pause, error.retryAfterMs);
    }
    if (job?.status === 'succeeded') return job;
    if (job?.status === 'failed' || job?.status === 'cancelled') {
      throw new MetadataJobFailure(
        job.error?.message || t`Try again`,
        job.error?.code ?? '',
        job.id
      );
    }
    if (Date.now() >= deadline) {
      throw new Error(t`Metadata refresh is still running. Check Activity for progress.`);
    }
    await wait(Math.min(pause, Math.max(0, deadline - Date.now())), signal);
    interval = Math.min(LONGEST_POLL_MS, Math.round(interval * 1.5));
  }
};
