import React, { useEffect, useState } from 'react';
import { t } from '@lingui/core/macro';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';

import { librariesQueryOptions } from '../../platform/velvet/librarySelection';
import { formatRuntime } from '../movies/formatRuntime';
import {
  accountsQueryOptions,
  emptyPlayHistoryFilter,
  historyInfiniteQueryOptions,
  isDateRangeReversed,
  type BloemPlayHistoryEntry,
  type DeliveryIntent,
  type PlayHistoryFilter,
} from './activityApi';
import {
  bitrateLabel,
  deliveryLabel,
  formatWhen,
  percentOf,
  personLabel,
  resolutionLabel,
} from './activityFormat';
import PersonPanel from './PersonPanel';
import { openPersonPanel } from './personPanelStore';
import { ContinuousScroll } from '../scroll/ContinuousScroll';

const TITLE_DEBOUNCE_MS = 300;
const COLUMN_COUNT = 10;

// text-base keeps every field at 16px, so iOS Safari does not zoom in on focus.
const fieldClass =
  'mt-1 min-h-[44px] w-full min-w-0 rounded-md border border-noir-600 bg-noir-850 px-3 text-base text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400';
const labelClass = 'min-w-0 text-xs font-medium text-pearl-400';
const headClass = 'px-3 py-2 text-start font-medium text-pearl-400';
// Below lg a row is a small card (a two-column grid); from lg it is a table row.
const cellClass = 'min-w-0 lg:table-cell lg:px-3 lg:py-2 lg:align-top';

/** A value with its column name before it on small screens, where there is no table header. */
const Labelled: React.FC<{ label: string; children: React.ReactNode }> = ({ label, children }) => (
  <>
    <span className="me-1 text-pearl-500 lg:hidden">{label}</span>
    <span>{children}</span>
  </>
);

const Detail: React.FC<{ label: string; value: string }> = ({ label, value }) =>
  value ? (
    <div className="min-w-0">
      <dt className="text-pearl-500">{label}</dt>
      <dd className="mt-0.5 break-words text-pearl-200">{value}</dd>
    </div>
  ) : null;

const ViewingDetails: React.FC<{ viewing: BloemPlayHistoryEntry }> = ({ viewing }) => (
  <div role="region" aria-label={t`Viewing details`} className="px-3 py-3">
    <dl className="grid grid-cols-2 gap-3 text-xs sm:grid-cols-3 lg:grid-cols-4">
      <Detail label={t`Sessions`} value={String(viewing.sessionCount)} />
      <Detail label={t`Started`} value={formatWhen(viewing.startedAt)} />
      <Detail
        label={t`Ended`}
        value={viewing.endedAt ? formatWhen(viewing.endedAt) : t`Not ended`}
      />
      <Detail label={t`Resolution`} value={resolutionLabel(viewing.height)} />
      <Detail label={t`Bitrate`} value={bitrateLabel(viewing.bitrate)} />
      <Detail label={t`Encoder device`} value={viewing.executorDevice} />
      <Detail label={t`Device`} value={viewing.deviceLabel} />
      <Detail label={t`IP address`} value={viewing.clientIp} />
    </dl>
  </div>
);

const ViewingRow: React.FC<{
  viewing: BloemPlayHistoryEntry;
  expanded: boolean;
  onToggle: () => void;
}> = ({ viewing, expanded, onToggle }) => {
  const progress = percentOf(viewing.furthestPositionMs, viewing.durationMs);
  const detailsId = `play-history-details-${viewing.id}`;
  return (
    <>
      <tr
        onClick={onToggle}
        className={`grid cursor-pointer grid-cols-2 gap-x-3 gap-y-1 px-3 py-3 text-sm text-pearl-200 lg:table-row lg:p-0 ${expanded ? 'bg-noir-850' : 'hover:bg-noir-850'}`}
      >
        <td className={`${cellClass} col-span-2 whitespace-nowrap`}>
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={expanded ? detailsId : undefined}
            onClick={(event) => {
              event.stopPropagation();
              onToggle();
            }}
            className="min-h-[44px] text-start text-pearl-300 underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 lg:min-h-0"
          >
            {formatWhen(viewing.lastActivityAt)}
          </button>
        </td>
        <td className={`${cellClass} col-span-2 break-words font-medium text-pearl-100`}>
          <button
            type="button"
            onClick={(event) => {
              event.stopPropagation();
              openPersonPanel(viewing.accountDigest);
            }}
            className="min-h-[44px] break-words text-start underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 lg:min-h-0"
          >
            {personLabel(viewing)}
          </button>
        </td>
        <td className={`${cellClass} break-words text-pearl-400`}>{viewing.libraryName}</td>
        <td
          className={`${cellClass} order-first col-span-2 break-words font-medium text-pearl-50 lg:order-none lg:min-w-[12rem]`}
        >
          {viewing.sceneTitle || t`Untitled scene`}
        </td>
        <td className={`${cellClass} tabular-nums`}>
          <Labelled label={t`Watched`}>{formatRuntime(viewing.watchedMs) || '0m'}</Labelled>
        </td>
        <td className={`${cellClass} tabular-nums`}>
          <Labelled label={t`Progress`}>{progress === null ? '—' : `${progress}%`}</Labelled>
        </td>
        <td className={cellClass}>{viewing.completed ? t`Completed` : t`Partial`}</td>
        <td className={cellClass} title={viewing.executorDevice || undefined}>
          {deliveryLabel(viewing)}
        </td>
        <td className={`${cellClass} hidden break-words text-pearl-400`}>{viewing.deviceLabel}</td>
        <td className={`${cellClass} hidden break-all font-mono text-xs text-pearl-400`}>
          {viewing.clientIp}
        </td>
      </tr>
      {expanded && (
        <tr id={detailsId} className="block bg-noir-850 lg:table-row">
          <td colSpan={COLUMN_COUNT} className="block lg:table-cell">
            <ViewingDetails viewing={viewing} />
          </td>
        </tr>
      )}
    </>
  );
};

/** Waits until `value` has not changed for `delay` ms. */
const useDebounced = <T,>(value: T, delay: number): T => {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), delay);
    return () => clearTimeout(timer);
  }, [value, delay]);
  return settled;
};

/**
 * Every viewing in the play log (Bloem), newest first: who watched what, for how long, how far,
 * and how it was delivered. Dates are the viewer's local days.
 */
const PlayHistoryAdmin: React.FC = () => {
  const [filter, setFilter] = useState<Omit<PlayHistoryFilter, 'q'>>(emptyPlayHistoryFilter);
  const [title, setTitle] = useState('');
  const q = useDebounced(title.trim(), TITLE_DEBOUNCE_MS);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const accounts = useQuery(accountsQueryOptions());
  const libraries = useQuery(librariesQueryOptions());
  const history = useInfiniteQuery(historyInfiniteQueryOptions({ ...filter, q }));
  const viewings = history.data?.pages.flatMap((page) => page.items) ?? [];
  const reversed = isDateRangeReversed(filter);

  const update = <K extends keyof typeof filter>(key: K, value: (typeof filter)[K]) =>
    setFilter((current) => ({ ...current, [key]: value }));

  return (
    <section
      id="play-history"
      aria-labelledby="play-history-heading"
      className="admin-section-anchor"
    >
      <h2 id="play-history-heading" className="text-lg font-semibold text-pearl-50">
        {t`Play History`}
      </h2>
      <p className="mt-1 max-w-2xl text-sm text-pearl-500">
        {t`Every viewing, newest first. Watched time counts only what was played; seeking and pausing add nothing. Select a viewing for its details.`}
      </p>

      <div className="mt-5 grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <label className={labelClass}>
          {t`Person`}
          <select
            value={filter.accountDigest}
            onChange={(event) => update('accountDigest', event.target.value)}
            className={fieldClass}
          >
            <option value="">{t`Everyone`}</option>
            {(accounts.data ?? []).map((account) => (
              <option key={account.accountDigest} value={account.accountDigest}>
                {personLabel(account)}
              </option>
            ))}
          </select>
        </label>
        <label className={labelClass}>
          {t`Library`}
          <select
            value={filter.libraryId}
            onChange={(event) => update('libraryId', event.target.value)}
            className={fieldClass}
          >
            <option value="">{t`All libraries`}</option>
            {(libraries.data ?? []).map((library) => (
              <option key={library.id} value={library.id}>
                {library.name}
              </option>
            ))}
          </select>
        </label>
        <label className={labelClass}>
          {t`Title`}
          <input
            type="search"
            value={title}
            onChange={(event) => setTitle(event.target.value)}
            placeholder={t`Search titles`}
            className={fieldClass}
          />
        </label>
        <label className={labelClass}>
          {t`Completed`}
          <select
            value={filter.completed}
            onChange={(event) =>
              update('completed', event.target.value as PlayHistoryFilter['completed'])
            }
            className={fieldClass}
          >
            <option value="">{t`All viewings`}</option>
            <option value="true">{t`Completed`}</option>
            <option value="false">{t`Partial`}</option>
          </select>
        </label>
        <label className={labelClass}>
          {t`Delivery`}
          <select
            value={filter.intent}
            onChange={(event) => update('intent', event.target.value as '' | DeliveryIntent)}
            className={fieldClass}
          >
            <option value="">{t`All deliveries`}</option>
            <option value="direct">{t`Direct`}</option>
            <option value="remux">{t`Remux`}</option>
            <option value="transcode">{t`Transcode`}</option>
          </select>
        </label>
        <label className={labelClass}>
          {t`From`}
          <input
            type="date"
            value={filter.from}
            max={filter.to || undefined}
            onChange={(event) => update('from', event.target.value)}
            className={fieldClass}
          />
        </label>
        <label className={labelClass}>
          {t`To`}
          <input
            type="date"
            value={filter.to}
            min={filter.from || undefined}
            onChange={(event) => update('to', event.target.value)}
            className={fieldClass}
          />
        </label>
      </div>

      {reversed && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {t`The end date is before the start date.`}
        </p>
      )}
      {history.isError && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {t`Couldn’t load the play history — try refreshing`}
        </p>
      )}

      <div className="mt-6 overflow-hidden rounded-lg border border-noir-700 bg-noir-900">
        {history.isPending && !reversed ? (
          <p role="status" className="p-4 text-sm text-pearl-500">
            {t`Loading play history…`}
          </p>
        ) : viewings.length === 0 ? (
          <p className="p-4 text-sm text-pearl-500">{t`No viewings match these filters.`}</p>
        ) : (
          <>
            {/* From lg the list is a table; it scrolls inside this box if the columns need more room. */}
            <div className="relative lg:overflow-x-auto">
              <table className="block w-full text-sm lg:table">
                <thead className="hidden bg-noir-850 lg:table-header-group">
                  <tr>
                    <th scope="col" className={headClass}>
                      {t`When`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Person`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Library`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Title`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Watched`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Progress`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Status`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Delivery`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`Device`}
                    </th>
                    <th scope="col" className={headClass}>
                      {t`IP`}
                    </th>
                  </tr>
                </thead>
                <tbody className="block divide-y divide-noir-800 lg:table-row-group">
                  {viewings.map((viewing) => (
                    <ViewingRow
                      key={viewing.id}
                      viewing={viewing}
                      expanded={expandedId === viewing.id}
                      onToggle={() =>
                        setExpandedId((current) => (current === viewing.id ? null : viewing.id))
                      }
                    />
                  ))}
                </tbody>
              </table>
            </div>
            {history.hasNextPage && (
              <button
                type="button"
                onClick={() => void history.fetchNextPage()}
                disabled={history.isFetchingNextPage}
                className="min-h-[44px] w-full border-t border-noir-700 px-4 text-sm text-pearl-300 transition-colors hover:bg-noir-850 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-crimson-400 disabled:opacity-50"
              >
                {history.isFetchingNextPage ? t`Loading…` : t`Load more`}
              </button>
            )}
            <ContinuousScroll pager={history} />
          </>
        )}
      </div>
      <PersonPanel />
    </section>
  );
};

export default PlayHistoryAdmin;
