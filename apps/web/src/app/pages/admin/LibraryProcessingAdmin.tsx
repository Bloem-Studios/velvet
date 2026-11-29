import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { getFormattingLocale } from '../../../i18n/formattingLocale';
import { useAdminMutation } from '../../../platform/admin/adminMutation';
import {
  libraryProcessingQuery,
  retryProcessingFailureMutation,
} from '../../../platform/admin/libraryProcessingQueries';

const LibraryProcessingAdmin: React.FC<{ libraryId: string }> = ({ libraryId }) => {
  const query = useQuery(libraryProcessingQuery(libraryId));
  const retry = useAdminMutation(retryProcessingFailureMutation);
  const summary = query.data;
  const heading = !summary
    ? 'Media processing'
    : summary.thumbnails.pending + summary.thumbnails.running > 0
      ? 'Thumbnails still processing'
      : summary.inspections.pending + summary.inspections.running > 0
        ? 'Media inspection still processing'
        : summary.inspections.failed + summary.thumbnails.failed > 0
          ? 'Media processing needs attention'
          : 'Media processing complete';

  return (
    <section
      id="media-processing"
      aria-label="Media processing"
      className="admin-section-anchor mt-10 space-y-3 border-t border-noir-700 pt-8"
    >
      <h2 className="text-lg font-semibold text-pearl-50">Media processing</h2>
      {summary ? (
        <p className="text-sm font-medium text-pearl-100" aria-live="polite">
          {heading}
        </p>
      ) : null}
      {query.isPending ? (
        <p className="text-sm text-pearl-500">Loading processing status…</p>
      ) : null}
      {query.isError ? (
        <div role="alert" className="text-sm text-pearl-300">
          Processing status could not be loaded.
          <button
            type="button"
            onClick={() => void query.refetch()}
            className="ms-3 min-h-[44px] text-crimson-300 underline"
          >
            Try again
          </button>
        </div>
      ) : null}
      {summary ? (
        <>
          <dl className="space-y-2 text-sm text-pearl-400">
            {(
              [
                ['Inspections', summary.inspections],
                ['Scene thumbnails', summary.thumbnails],
              ] as const
            ).map(([label, counts]) => (
              <div key={label} className="flex flex-wrap gap-x-4 gap-y-1">
                <dt className="font-medium text-pearl-200">{label}</dt>
                <dd>
                  {counts.ready.toLocaleString(getFormattingLocale())} ready ·{' '}
                  {counts.pending.toLocaleString(getFormattingLocale())} waiting ·{' '}
                  {counts.running.toLocaleString(getFormattingLocale())} running ·{' '}
                  {counts.failed.toLocaleString(getFormattingLocale())} failed
                </dd>
              </div>
            ))}
          </dl>
          {summary.failures.length ? (
            <ul className="divide-y divide-noir-700">
              {summary.failures.map((failure) => (
                <li
                  key={`${failure.kind}-${failure.id}`}
                  className="flex flex-wrap items-center justify-between gap-3 py-3"
                >
                  <div className="min-w-0 flex-1 text-sm">
                    <p className="text-pearl-300">
                      {failure.message || 'Processing failed. Check source availability and retry.'}
                    </p>
                    <p className="mt-1 break-words text-xs text-pearl-500">
                      {failure.kind} · {failure.id} · {failure.code}
                    </p>
                  </div>
                  <button
                    type="button"
                    aria-label={`Retry ${failure.kind} ${failure.id}`}
                    disabled={retry.isPending}
                    onClick={() => retry.mutate({ libraryId, failure })}
                    className="min-h-[44px] rounded-md border border-noir-600 px-3 text-sm text-pearl-200 hover:bg-noir-800 disabled:opacity-45"
                  >
                    Retry {failure.kind}
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
        </>
      ) : null}
      {retry.isError ? (
        <p role="alert" className="text-sm text-crimson-200">
          The retry could not be queued. Refresh the status and try again.
        </p>
      ) : null}
    </section>
  );
};

export default LibraryProcessingAdmin;
