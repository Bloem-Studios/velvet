import React from 'react';
import { useQueries } from '@tanstack/react-query';
import { Trans } from '@lingui/react/macro';
import { t } from '@lingui/core/macro';

import { getFormattingLocale } from '../../../i18n/formattingLocale';
import {
  metadataProviderBacklogQuery,
  type MetadataProviderBacklogItem,
} from '../../../platform/admin/metadataBacklog';

interface BacklogLibrary {
  id: string;
  name: string;
}

const formatWhen = (value?: string): string =>
  value
    ? new Intl.DateTimeFormat(getFormattingLocale(), { dateStyle: 'medium', timeStyle: 'short' }).format(
        new Date(value)
      )
    : '—';

const formatCount = (value: number): string => new Intl.NumberFormat(getFormattingLocale()).format(value);

/** Why a provider is held, in words; an unknown code is shown as it is. */
const holdReasonText = (reason: string): string => {
  if (reason === 'retry_after') return t`The service asked Velvet to wait until then.`;
  if (reason === 'rate_limited') return t`The service limited requests, so Velvet waits a minute.`;
  return t`Reason: ${reason}`;
};

const HoldCell: React.FC<{ item: MetadataProviderBacklogItem }> = ({ item }) => {
  const hold = item.hold;
  if (!hold) return <span className="text-pearl-500">{t`None`}</span>;
  if (!hold.active)
    return (
      <span className="text-pearl-400">
        <Trans>
          Ended <time dateTime={hold.until}>{formatWhen(hold.until)}</time>
        </Trans>
      </span>
    );
  const deferred = formatCount(hold.deferredTargets);
  return (
    <span className="text-amber-200">
      <Trans>
        Until <time dateTime={hold.until}>{formatWhen(hold.until)}</time>
      </Trans>
      {hold.reason ? <span className="block text-xs">{holdReasonText(hold.reason)}</span> : null}
      <span className="block text-xs">{t`${deferred} lookups wait for it to end`}</span>
    </span>
  );
};

/**
 * Each provider's lookup backlog per library: how many lookups are due and how far behind they
 * are, how many entities were fetched lately, the last success and error, and any Provider Hold.
 */
const MetadataLookupBacklog: React.FC<{ libraries: BacklogLibrary[] }> = ({ libraries }) => {
  const queries = useQueries({
    queries: libraries.map((library) => metadataProviderBacklogQuery(library.id)),
  });
  if (!libraries.length) return null;
  const paused = queries.some((query) => query.data?.metadataLookupsPaused);
  return (
    <div className="mt-8">
      <h3 className="text-sm font-medium text-pearl-100">
        <Trans>Lookup backlog</Trans>
      </h3>
      <p className="mt-1 text-xs leading-5 text-pearl-400">
        <Trans>
          Lookups run on their own, apart from GPU/CPU work. A scene that is opened or played is
          looked up right away when it is due. A hold means the service asked Velvet to wait: no
          lookups are sent to it until the hold ends, and the lookups that came due wait for that
          time. A hold that has ended has no effect.
        </Trans>
      </p>
      {paused ? (
        <p role="status" className="mt-2 text-sm text-amber-200">
          <Trans>Metadata lookups are paused. Resume them from Background activity.</Trans>
        </p>
      ) : null}
      {libraries.map((library, index) => {
        const query = queries[index];
        const items = query?.data?.items ?? [];
        return (
          <div key={library.id} className="mt-3">
            {libraries.length > 1 ? (
              <h4 className="text-xs font-medium uppercase tracking-wide text-pearl-400">
                {library.name}
              </h4>
            ) : null}
            {query?.isError ? (
              <p role="alert" className="mt-1 text-sm text-crimson-200">
                <Trans>The lookup backlog could not be loaded.</Trans>
              </p>
            ) : !query?.data ? (
              <p role="status" className="mt-1 text-sm text-pearl-400">{t`Loading…`}</p>
            ) : !items.length ? (
              <p className="mt-1 text-sm text-pearl-400">
                <Trans>No providers in this library.</Trans>
              </p>
            ) : (
              <div className="mt-1 overflow-x-auto rounded-lg border border-noir-700">
                <table className="min-w-full text-start text-sm">
                  <caption className="sr-only">{t`Lookup backlog for ${library.name}`}</caption>
                  <thead className="bg-noir-900/60 text-xs text-pearl-400">
                    <tr>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Provider`}</th>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Due now`}</th>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Oldest due`}</th>
                      <th
                        scope="col"
                        className="px-3 py-2 font-medium"
                      >{t`Fetched (24 h / 7 d)`}</th>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Last success`}</th>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Last error`}</th>
                      <th scope="col" className="px-3 py-2 font-medium">{t`Hold`}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-noir-800 text-pearl-200 tabular-nums">
                    {items.map((item) => (
                      <tr key={item.providerId}>
                        <th scope="row" className="px-3 py-2 font-medium text-pearl-100">
                          {item.name}
                          {!item.enabled || !item.outboundEnabled ? (
                            <span className="block text-xs font-normal text-pearl-500">{t`Off`}</span>
                          ) : null}
                        </th>
                        <td className="px-3 py-2">
                          {t`${formatCount(item.overdue)} of ${formatCount(item.targets)}`}
                        </td>
                        <td className="px-3 py-2">{formatWhen(item.oldestDueAt)}</td>
                        <td className="px-3 py-2">
                          {formatCount(item.fetched24h)} / {formatCount(item.fetched7d)}
                        </td>
                        <td className="px-3 py-2">{formatWhen(item.lastSuccessAt)}</td>
                        <td className="px-3 py-2">
                          {formatWhen(item.lastErrorAt)}
                          {item.lastErrorCode ? (
                            <span className="block text-xs text-pearl-400">
                              {item.lastErrorCode}
                            </span>
                          ) : null}
                        </td>
                        <td className="px-3 py-2">
                          <HoldCell item={item} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
};

export default MetadataLookupBacklog;
