import React, { useState } from 'react';
import { t } from '@lingui/core/macro';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';

import { formatRuntime } from '../movies/formatRuntime';
import {
  bloemActivityKeys,
  liveActivityQueryOptions,
  stopSession,
  type BloemLiveSession,
} from './activityApi';
import {
  bitrateLabel,
  deliveryLabel,
  percentOf,
  personLabel,
  resolutionLabel,
  startedAgoLabel,
} from './activityFormat';
import PersonPanel from './PersonPanel';
import { openPersonPanel } from './personPanelStore';

const SessionCard: React.FC<{
  session: BloemLiveSession;
  now: number;
  stopping: boolean;
  onStop: () => void;
}> = ({ session, now, stopping, onStop }) => {
  const person = personLabel(session);
  const title = session.sceneTitle || t`Untitled scene`;
  const percent = percentOf(session.positionMs, session.durationMs);
  const position = formatRuntime(session.positionMs) || '0m';
  const duration = formatRuntime(session.durationMs);
  const facts = [resolutionLabel(session.height), bitrateLabel(session.bitrate)].filter(Boolean);
  return (
    <article
      aria-label={t`${person} watching ${title}`}
      className="flex min-w-0 flex-col gap-3 rounded-lg border border-noir-700 bg-noir-900 p-4"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <button
            type="button"
            onClick={() => openPersonPanel(session.accountDigest)}
            className="min-h-[44px] break-words text-start text-sm font-medium text-pearl-100 underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
          >
            {person}
          </button>
          <p className="mt-0.5 text-xs text-pearl-500">{startedAgoLabel(session.startedAt, now)}</p>
        </div>
        <button
          type="button"
          onClick={onStop}
          disabled={stopping}
          aria-label={t`Stop ${person}’s stream`}
          className="min-h-[44px] shrink-0 rounded-md border border-crimson-700 px-3 text-sm text-crimson-200 transition-colors hover:bg-crimson-950/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50"
        >
          {stopping ? t`Stopping…` : t`Stop`}
        </button>
      </div>

      <div className="min-w-0">
        <Link
          to="/scene/$id"
          params={{ id: session.sceneId }}
          className="break-words text-base font-semibold text-pearl-50 hover:text-crimson-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
        >
          {title}
        </Link>
        {session.libraryName && <p className="text-xs text-pearl-500">{session.libraryName}</p>}
      </div>

      <div>
        <div
          role="progressbar"
          aria-label={t`Playback position`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent ?? undefined}
          className="h-1.5 overflow-hidden rounded-full bg-noir-700"
        >
          <div className="h-full bg-crimson-500" style={{ width: `${percent ?? 0}%` }} />
        </div>
        <p className="mt-1 text-xs tabular-nums text-pearl-400">
          {duration ? `${position} / ${duration}` : position}
        </p>
      </div>

      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span
          title={session.executorDevice || undefined}
          className="rounded-full bg-noir-800 px-2 py-0.5 font-medium text-pearl-200"
        >
          {deliveryLabel(session)}
        </span>
        {facts.map((fact) => (
          <span key={fact} className="text-pearl-400">
            {fact}
          </span>
        ))}
      </div>

      {(session.clientIp || session.deviceLabel) && (
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
          {session.deviceLabel && (
            <>
              <dt className="text-pearl-500">{t`Device`}</dt>
              <dd className="break-words text-pearl-300">{session.deviceLabel}</dd>
            </>
          )}
          {session.clientIp && (
            <>
              <dt className="text-pearl-500">{t`IP`}</dt>
              <dd className="break-all font-mono text-pearl-300">{session.clientIp}</dd>
            </>
          )}
        </dl>
      )}
    </article>
  );
};

/**
 * Who is watching what right now (Bloem). Refreshes every 5 seconds while the page is visible;
 * Stop revokes a session through Core, and the viewer can press Retry to start again.
 */
const NowPlayingAdmin: React.FC = () => {
  const queryClient = useQueryClient();
  const live = useQuery(liveActivityQueryOptions());
  const [error, setError] = useState<string | null>(null);
  const stop = useMutation({
    mutationFn: (sessionId: string) => stopSession(sessionId),
    onMutate: () => setError(null),
    onSettled: () => queryClient.invalidateQueries({ queryKey: bloemActivityKeys.live() }),
    onError: () => setError(t`Couldn’t stop this stream — try again`),
  });
  const sessions = live.data ?? [];
  // Read at render: the list refreshes every few seconds, so "started … ago" keeps up.
  const now = Date.now();

  return (
    <section
      id="now-playing"
      aria-labelledby="now-playing-heading"
      className="admin-section-anchor"
    >
      <h2 id="now-playing-heading" className="text-lg font-semibold text-pearl-50">
        {t`Now Playing`}
      </h2>
      <p className="mt-1 max-w-2xl text-sm text-pearl-500">
        {t`Streams playing now. This page refreshes every few seconds. Stopping a stream ends it for the viewer, who can start it again.`}
      </p>
      {error && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {error}
        </p>
      )}
      {live.isPending ? (
        <p role="status" className="mt-6 text-sm text-pearl-500">
          {t`Loading streams…`}
        </p>
      ) : live.isError && sessions.length === 0 ? (
        <p role="alert" className="mt-6 text-sm text-crimson-300">
          {t`Couldn’t load the streams playing now — try refreshing`}
        </p>
      ) : sessions.length === 0 ? (
        <p className="mt-6 text-sm text-pearl-500">{t`Nobody is watching right now.`}</p>
      ) : (
        <div className="mt-6 grid gap-4 md:grid-cols-2 2xl:grid-cols-3">
          {sessions.map((session) => (
            <SessionCard
              key={session.sessionId}
              session={session}
              now={now}
              stopping={stop.isPending && stop.variables === session.sessionId}
              onStop={() => {
                if (window.confirm(t`Stop this stream? The viewer can restart it.`))
                  stop.mutate(session.sessionId);
              }}
            />
          ))}
        </div>
      )}
      <PersonPanel />
    </section>
  );
};

export default NowPlayingAdmin;
