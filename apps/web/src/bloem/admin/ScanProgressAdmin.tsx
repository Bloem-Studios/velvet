import React, { useRef } from 'react';
import { t } from '@lingui/core/macro';
import { queryOptions, useQueries, useQuery } from '@tanstack/react-query';

import { libraryScansQuery } from '../../platform/admin/libraryScansQueries';
import { isActiveLibraryScan, type ScanJob } from '../../platform/admin/libraryScansApi';
import { librariesQueryOptions } from '../../platform/velvet/librarySelection';
import { filesDone, scanEta, scanRate, type ScanSample } from './scanRate';

// Every read of a library's scans is an audited `administer` call upstream (two audit rows each),
// so the page polls no faster than it must: a library whose newest scan is active is read every
// 10 s (a scan runs for hours or days; upstream's settings page uses 2.5 s, about 2,880 audit rows
// an hour, this page 720); an idle library is read once a minute, so a scan the scan queue or
// another admin starts still shows up without a reload (about 120 audit rows an hour).
export const ACTIVE_SCAN_POLL_MS = 10_000;
export const IDLE_SCAN_POLL_MS = 60_000;
// A minute and a half of polls at the active pace plus slack.
const MAX_SAMPLES = 12;

/** The active interval while upstream says the newest scan is active; else the idle interval. */
const scanProgressQuery = (libraryId: string) => {
  const options = libraryScansQuery(libraryId);
  const upstream = options.refetchInterval;
  return queryOptions({
    ...options,
    refetchInterval: (query) =>
      (typeof upstream === 'function' ? upstream(query) : upstream) ? ACTIVE_SCAN_POLL_MS : IDLE_SCAN_POLL_MS,
    refetchIntervalInBackground: false,
  });
};

// The browser's locale for digits and separators; unit labels go through Lingui.
const integerFormat = new Intl.NumberFormat();
const decimalFormats = [1, 2].map(
  (digits) =>
    new Intl.NumberFormat(undefined, {
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
    })
);
const number = (value: number): string => integerFormat.format(value);
const decimal = (value: number, digits: 1 | 2): string => decimalFormats[digits - 1].format(value);

const formatBytes = (bytes: number): string => {
  if (bytes >= 1e12) {
    const amount = decimal(bytes / 1e12, 2);
    return t`${amount} TB`;
  }
  if (bytes >= 1e9) {
    const amount = decimal(bytes / 1e9, 2);
    return t`${amount} GB`;
  }
  const amount = decimal(bytes / 1e6, 1);
  return t`${amount} MB`;
};

const formatBytesRate = (bytesPerSecond: number): string => {
  if (bytesPerSecond >= 1e9) {
    const amount = decimal(bytesPerSecond / 1e9, 2);
    return t`${amount} GB/s`;
  }
  const amount = decimal(bytesPerSecond / 1e6, 1);
  return t`${amount} MB/s`;
};

const formatFilesRate = (filesPerSecond: number): string => {
  const amount = decimal(filesPerSecond, 1);
  return t`${amount} files/s`;
};

const formatDuration = (totalSeconds: number): string => {
  const total = Math.max(0, Math.round(totalSeconds));
  if (total < 60) return t`${total}s`;
  const minutes = Math.floor(total / 60);
  if (minutes < 60) {
    const seconds = String(total % 60).padStart(2, '0');
    return t`${minutes}m ${seconds}s`;
  }
  const hours = Math.floor(minutes / 60);
  const restMinutes = String(minutes % 60).padStart(2, '0');
  return t`${hours}h ${restMinutes}m`;
};

const formatElapsed = (job: ScanJob, now: number): string => {
  const start = Date.parse(job.startedAt ?? job.createdAt);
  const end = job.completedAt ? Date.parse(job.completedAt) : now;
  return formatDuration(Math.max(0, Math.floor((end - start) / 1000)));
};

const statusLabel = (status: ScanJob['status']): string => {
  switch (status) {
    case 'queued':
      return t`Queued`;
    case 'running':
      return t`Running`;
    case 'cancelling':
      return t`Cancelling`;
    case 'completed':
      return t`Completed`;
    case 'failed':
      return t`Failed`;
    case 'cancelled':
      return t`Cancelled`;
  }
};

const phaseLabel = (phase: ScanJob['phase']): string => {
  switch (phase) {
    case 'queued':
      return t`Waiting to start`;
    case 'discovering':
      return t`Discovering`;
    case 'verifying':
      return t`Verifying`;
    case 'reconciling':
      return t`Reconciling`;
    case 'complete':
      return t`Done`;
  }
};

const statusTone = (status: ScanJob['status']): string =>
  status === 'failed'
    ? 'bg-crimson-950/60 text-crimson-200'
    : status === 'completed'
      ? 'bg-noir-800 text-pearl-200'
      : 'bg-noir-800 text-pearl-300';

const Stat: React.FC<{ label: string; value: string }> = ({ label, value }) => (
  <div className="min-w-0 rounded-md bg-noir-800/60 px-3 py-2">
    <dt className="text-xs text-pearl-500">{label}</dt>
    <dd className="mt-0.5 break-words text-sm font-medium tabular-nums text-pearl-100">{value}</dd>
  </div>
);

/** Keeps recent poll samples for one scan; a different scan id starts a fresh buffer. */
const useScanSamples = (job: ScanJob | undefined, polledAt: number): ScanSample[] => {
  const buffer = useRef<{ scanId: string | null; samples: ScanSample[] }>({
    scanId: null,
    samples: [],
  });
  if (!job) return [];
  if (buffer.current.scanId !== job.id) buffer.current = { scanId: job.id, samples: [] };
  const { samples } = buffer.current;
  if (polledAt > 0 && samples[samples.length - 1]?.at !== polledAt) {
    samples.push({ at: polledAt, bytesHashed: job.bytesHashed, filesDone: filesDone(job) });
    if (samples.length > MAX_SAMPLES) samples.splice(0, samples.length - MAX_SAMPLES);
  }
  return samples;
};

const LibraryScanCard: React.FC<{
  libraryName: string;
  job: ScanJob | undefined;
  polledAt: number;
  loading: boolean;
  failed: boolean;
}> = ({ libraryName, job, polledAt, loading, failed }) => {
  const samples = useScanSamples(job, polledAt);
  const rate = scanRate(samples);
  const now = Date.now();
  const active = job ? isActiveLibraryScan(job) : false;
  const verifying = job?.phase === 'verifying' && job.status !== 'queued';
  const done = job ? filesDone(job) : 0;
  const percent =
    job && job.observedFiles > 0 ? Math.min(100, Math.floor((done / job.observedFiles) * 100)) : 0;
  const doneText = number(done);
  const observedText = job ? number(job.observedFiles) : '';
  const eta = job && active ? scanEta(job, rate) : null;
  const etaText =
    !job || !active
      ? null
      : job.status === 'queued'
        ? t`Waiting to start`
        : job.phase !== 'verifying'
          ? t`Counting files…`
          : eta !== null
            ? formatDuration(eta)
            : t`Estimating…`;

  return (
    <article
      aria-label={t`${libraryName} scan`}
      className="flex min-w-0 flex-col gap-3 rounded-lg border border-noir-700 bg-noir-900 p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="min-w-0 break-words text-base font-semibold text-pearl-50">{libraryName}</h3>
        {job && (
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <span className={`rounded-full px-2 py-0.5 font-medium ${statusTone(job.status)}`}>
              {statusLabel(job.status)}
            </span>
            {job.status !== 'queued' && (
              <span className="text-pearl-400">{phaseLabel(job.phase)}</span>
            )}
          </div>
        )}
      </div>

      {!job ? (
        <p className={failed ? 'text-sm text-crimson-300' : 'text-sm text-pearl-500'}>
          {loading ? t`Loading…` : failed ? t`Couldn’t load this scan` : t`No scans yet`}
        </p>
      ) : (
        <>
          {verifying && (
            <div>
              <div
                role="progressbar"
                aria-label={t`Files processed`}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={percent}
                className="h-1.5 overflow-hidden rounded-full bg-noir-700"
              >
                <div className="h-full bg-crimson-500" style={{ width: `${percent}%` }} />
              </div>
              <p className="mt-1 text-xs tabular-nums text-pearl-400">
                {t`${doneText} / ${observedText} · ${percent}%`}
              </p>
            </div>
          )}
          <dl className="grid grid-cols-2 gap-2 sm:grid-cols-3">
            <Stat label={t`Observed`} value={number(job.observedFiles)} />
            <Stat label={t`Hashed`} value={number(job.hashedFiles)} />
            <Stat label={t`Unchanged`} value={number(job.unchangedFiles)} />
            <Stat label={t`Files failed`} value={number(job.failedFiles)} />
            <Stat label={t`Read`} value={formatBytes(job.bytesHashed)} />
            <Stat label={t`Elapsed`} value={formatElapsed(job, now)} />
            {active && (
              <>
                <Stat label={t`Read rate`} value={formatBytesRate(rate.bytesPerSecond)} />
                <Stat label={t`Speed`} value={formatFilesRate(rate.filesPerSecond)} />
                <Stat label={t`Time left`} value={etaText ?? ''} />
              </>
            )}
          </dl>
          {job.error && <p className="break-words text-sm text-crimson-200">{job.error}</p>}
        </>
      )}
    </article>
  );
};

/**
 * Scan progress for every library (Bloem): each library's newest scan with files, bytes read,
 * live rate and, while verifying, an ETA. While the page is visible, a running scan refreshes every
 * few seconds and an idle library once a minute (see IDLE_SCAN_POLL_MS).
 */
const ScanProgressAdmin: React.FC = () => {
  const libraries = useQuery(librariesQueryOptions());
  const list = libraries.data ?? [];
  const scans = useQueries({
    queries: list.map((library) => scanProgressQuery(library.id)),
  });

  return (
    <section
      id="scan-progress"
      aria-labelledby="scan-progress-heading"
      className="admin-section-anchor"
    >
      <h2 id="scan-progress-heading" className="text-lg font-semibold text-pearl-50">
        {t`Scan Progress`}
      </h2>
      <p className="mt-1 max-w-2xl text-sm text-pearl-500">
        {t`The newest scan of every library. Running scans refresh every few seconds, the others once a minute; rates cover the last minute.`}
      </p>
      {libraries.isPending ? (
        <p role="status" className="mt-6 text-sm text-pearl-500">
          {t`Loading libraries…`}
        </p>
      ) : libraries.isError && list.length === 0 ? (
        <p role="alert" className="mt-6 text-sm text-crimson-300">
          {t`Couldn’t load the libraries — try refreshing`}
        </p>
      ) : list.length === 0 ? (
        <p className="mt-6 text-sm text-pearl-500">{t`There are no libraries yet.`}</p>
      ) : (
        <div className="mt-6 grid gap-4 md:grid-cols-2 2xl:grid-cols-3">
          {list.map((library, index) => (
            <LibraryScanCard
              key={library.id}
              libraryName={library.name}
              job={scans[index]?.data?.[0]}
              polledAt={scans[index]?.dataUpdatedAt ?? 0}
              loading={scans[index]?.isPending ?? true}
              failed={scans[index]?.isError ?? false}
            />
          ))}
        </div>
      )}
    </section>
  );
};

export default ScanProgressAdmin;
