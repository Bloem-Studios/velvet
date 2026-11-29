import React, { useState } from 'react';
import { t } from '@lingui/core/macro';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { getFormattingLocale } from '../../../i18n/formattingLocale';
import { adminDeviceCredentialsQueryOptions } from '../../../platform/query/deviceTokenQueryOptions';
import { queryKeys } from '../../../platform/query/keys';
import { adminRevokeDeviceCredential } from '../../../platform/velvet/deviceCredentialsSdk';

const headClass = 'px-3 py-2 text-start font-medium text-pearl-400';
const cellClass = 'px-3 py-2 align-top text-pearl-200';

const formatWhen = (value: string): string => {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? value
    : date.toLocaleString(getFormattingLocale(), { dateStyle: 'medium', timeStyle: 'short' });
};

/**
 * Every account's media players: paired Jellyfin apps and username-and-code
 * sign-ins. Settings → Devices shows only the viewer's own; this is where an administrator sees
 * and removes other accounts' players. Core knows an account only by its account id, so players
 * are grouped by a short form of it. Removing one signs that player out on its next request.
 */
const MediaPlayersAdmin: React.FC = () => {
  const queryClient = useQueryClient();
  const players = useQuery(adminDeviceCredentialsQueryOptions());
  const [confirm, setConfirm] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const revoke = useMutation({
    mutationFn: (credentialId: string) => adminRevokeDeviceCredential(credentialId),
    onMutate: () => setError(null),
    onSuccess: async () => {
      setConfirm(null);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.adminDeviceCredentials() }),
        queryClient.invalidateQueries({ queryKey: queryKeys.deviceTokens() }),
      ]);
    },
    onError: () => setError(t`Couldn’t remove this player — try again`),
  });
  const items = players.data ?? [];

  return (
    <section
      id="media-players"
      aria-labelledby="media-players-heading"
      className="admin-section-anchor"
    >
      <h2 id="media-players-heading" className="text-lg font-semibold text-pearl-50">
        {t`Media players`}
      </h2>
      <p className="mt-1 max-w-2xl text-sm text-pearl-500">
        {t`Every account’s paired players and sign-in codes. Removing one signs that player out at its next request.`}
      </p>
      {error && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {error}
        </p>
      )}
      {players.isLoading ? (
        <p role="status" className="mt-6 text-sm text-pearl-500">
          {t`Loading media players…`}
        </p>
      ) : players.isError ? (
        <p role="alert" className="mt-6 text-sm text-crimson-300">
          {t`Couldn’t load media players — try refreshing`}
        </p>
      ) : items.length === 0 ? (
        <p className="mt-6 text-sm text-pearl-500">{t`No media players are signed in.`}</p>
      ) : (
        <div className="mt-6 overflow-x-auto rounded-lg border border-noir-700">
          <table className="min-w-full text-sm">
            <thead className="bg-noir-850">
              <tr>
                <th scope="col" className={headClass}>
                  {t`Device`}
                </th>
                <th scope="col" className={headClass}>
                  {t`App`}
                </th>
                <th scope="col" className={headClass}>
                  {t`Account`}
                </th>
                <th scope="col" className={headClass}>
                  {t`Last used`}
                </th>
                <th scope="col" className={headClass}>
                  <span className="sr-only">{t`Remove`}</span>
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-noir-800">
              {items.map((listed) => {
                // A paired player that named neither its device nor its app has no name.
                const player = { ...listed, deviceName: listed.deviceName || t`Media player` };
                return (
                  <tr key={player.id}>
                    <td className={cellClass}>{player.deviceName}</td>
                    <td className={cellClass}>
                      {player.paired
                        ? [player.clientName, player.clientVersion].filter(Boolean).join(' ') ||
                          t`Paired`
                        : t`Username and code`}
                    </td>
                    <td className={`${cellClass} font-mono text-xs`} title={player.accountId}>
                      {player.accountId.slice(0, 12)}
                    </td>
                    <td className={cellClass}>
                      {player.lastUsedAt ? formatWhen(player.lastUsedAt) : t`Never used`}
                    </td>
                    <td className={`${cellClass} text-end whitespace-nowrap`}>
                      {confirm === player.id ? (
                        <span className="inline-flex gap-1.5">
                          <button
                            type="button"
                            className="px-2.5 py-1 bg-crimson-600 hover:bg-crimson-500 text-pearl-50 text-xs font-medium rounded"
                            disabled={revoke.isPending}
                            onClick={() => revoke.mutate(player.id)}
                          >
                            {t`Remove`}
                          </button>
                          <button
                            type="button"
                            className="px-2.5 py-1 bg-noir-600 hover:bg-noir-500 text-pearl-300 text-xs rounded"
                            onClick={() => setConfirm(null)}
                          >
                            {t`Cancel`}
                          </button>
                        </span>
                      ) : (
                        <button
                          type="button"
                          className="px-2.5 py-1 border border-noir-600 text-pearl-300 text-xs rounded hover:bg-noir-800"
                          aria-label={t`Remove ${player.deviceName}`}
                          onClick={() => setConfirm(player.id)}
                        >
                          {t`Remove`}
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
};

export default MediaPlayersAdmin;
