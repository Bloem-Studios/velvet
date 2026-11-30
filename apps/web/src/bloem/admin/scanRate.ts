import type { ScanJob } from '../../platform/admin/libraryScansApi';

export interface ScanSample {
  /** Milliseconds, when the poll landed. */
  at: number;
  bytesHashed: number;
  /** Files finished: hashed + unchanged + failed. */
  filesDone: number;
}

export interface ScanRate {
  bytesPerSecond: number;
  filesPerSecond: number;
}

/** Samples older than this (relative to the newest) do not count towards the rate. */
export const SCAN_RATE_WINDOW_MS = 60_000;

const NO_RATE: ScanRate = { bytesPerSecond: 0, filesPerSecond: 0 };

/** Rate between the oldest and newest sample within the last minute; zero without two distinct times. */
export const scanRate = (samples: readonly ScanSample[]): ScanRate => {
  if (samples.length < 2) return NO_RATE;
  const newest = samples[samples.length - 1];
  const oldest = samples.find((sample) => sample.at >= newest.at - SCAN_RATE_WINDOW_MS);
  if (!oldest || newest.at <= oldest.at) return NO_RATE;
  const seconds = (newest.at - oldest.at) / 1000;
  return {
    bytesPerSecond: Math.max(0, newest.bytesHashed - oldest.bytesHashed) / seconds,
    filesPerSecond: Math.max(0, newest.filesDone - oldest.filesDone) / seconds,
  };
};

type ProgressJob = Pick<
  ScanJob,
  'phase' | 'observedFiles' | 'hashedFiles' | 'unchangedFiles' | 'failedFiles'
>;

export const filesDone = (job: ProgressJob): number =>
  job.hashedFiles + job.unchangedFiles + job.failedFiles;

/** Seconds left: only while verifying, and only once files are moving. */
export const scanEta = (job: ProgressJob, rate: ScanRate): number | null => {
  if (job.phase !== 'verifying' || rate.filesPerSecond <= 0) return null;
  return Math.max(0, job.observedFiles - filesDone(job)) / rate.filesPerSecond;
};
