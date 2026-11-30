import React from 'react';
import { plural, t } from '@lingui/core/macro';
import { useQuery, type UseQueryResult } from '@tanstack/react-query';

import ModalDialogShell from '../../components/ModalDialogShell';
import { VelvetSdkError } from '../../platform/velvet/velvetSdkError';
import { formatRuntime } from '../movies/formatRuntime';
import {
  personQueryOptions,
  type BloemActivityPerson,
  type BloemLiveSession,
  type BloemPlayHistoryEntry,
} from './activityApi';
import { deliveryLabel, formatWhen, percentOf, personLabel } from './activityFormat';
import { closePersonPanel, usePersonPanel } from './personPanelStore';

const Section: React.FC<{ label: string; children: React.ReactNode }> = ({ label, children }) => (
  <section aria-label={label} className="min-w-0">
    <h3 className="text-sm font-semibold text-pearl-100">{label}</h3>
    <div className="mt-2">{children}</div>
  </section>
);

const Stat: React.FC<{ label: string; value: string }> = ({ label, value }) => (
  <div className="min-w-0">
    <dt className="text-xs text-pearl-500">{label}</dt>
    <dd className="mt-0.5 break-words text-sm font-medium tabular-nums text-pearl-100">
      {value || '—'}
    </dd>
  </div>
);

const LiveRow: React.FC<{ session: BloemLiveSession }> = ({ session }) => {
  const percent = percentOf(session.positionMs, session.durationMs);
  const position = formatRuntime(session.positionMs) || '0m';
  const duration = formatRuntime(session.durationMs);
  return (
    <li className="min-w-0 rounded-md border border-noir-700 bg-noir-900 p-3 text-xs">
      <p className="break-words text-sm font-medium text-pearl-50">
        {session.sceneTitle || t`Untitled scene`}
      </p>
      <div
        role="progressbar"
        aria-label={t`Playback position`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent ?? undefined}
        className="mt-2 h-1.5 overflow-hidden rounded-full bg-noir-700"
      >
        <div className="h-full bg-crimson-500" style={{ width: `${percent ?? 0}%` }} />
      </div>
      <p className="mt-1 tabular-nums text-pearl-400">
        {duration ? `${position} / ${duration}` : position}
      </p>
      <p className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-pearl-300">
        <span>{deliveryLabel(session)}</span>
        {session.deviceLabel && <span className="break-words">{session.deviceLabel}</span>}
      </p>
    </li>
  );
};

const RecentRow: React.FC<{ viewing: BloemPlayHistoryEntry }> = ({ viewing }) => {
  const progress = percentOf(viewing.furthestPositionMs, viewing.durationMs);
  const watched = formatRuntime(viewing.watchedMs) || '0m';
  return (
    <li className="min-w-0 py-2 text-xs">
      <p className="break-words text-sm text-pearl-100">
        {viewing.sceneTitle || t`Untitled scene`}
      </p>
      <p className="mt-0.5 flex flex-wrap gap-x-3 gap-y-0.5 text-pearl-400">
        <span>{formatWhen(viewing.lastActivityAt)}</span>
        <span>{t`Watched ${watched}`}</span>
        {progress !== null && <span>{`${progress}%`}</span>}
        <span>{viewing.completed ? t`Completed` : t`Partial`}</span>
        <span>{deliveryLabel(viewing)}</span>
      </p>
    </li>
  );
};

const SeenRow: React.FC<{
  name: string;
  mono?: boolean;
  plays: number;
  firstSeen: string;
  lastSeen: string;
}> = ({ name, mono, plays, firstSeen, lastSeen }) => {
  const count = plural(plays, { one: '# play', other: '# plays' });
  const first = formatWhen(firstSeen);
  const last = formatWhen(lastSeen);
  return (
    <li className="min-w-0 py-2 text-xs">
      <p className={`text-sm text-pearl-100 ${mono ? 'break-all font-mono' : 'break-words'}`}>
        {name}
      </p>
      <p className="mt-0.5 text-pearl-400">{t`${count} · first seen ${first} · last seen ${last}`}</p>
    </li>
  );
};

const PersonBody: React.FC<{ data: BloemActivityPerson }> = ({ data }) => {
  const watched = formatRuntime(data.watchedMs) || '0m';
  return (
    <div className="flex flex-col gap-6">
      {data.email && <p className="break-all text-sm text-pearl-300">{data.email}</p>}
      <Section label={t`Totals`}>
        <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3">
          <Stat label={t`Plays`} value={String(data.plays)} />
          <Stat label={t`Watch time`} value={watched} />
          <Stat label={t`Completion`} value={`${Math.round(data.completionRate * 100)}%`} />
          <Stat label={t`First played`} value={formatWhen(data.firstPlayedAt)} />
          <Stat label={t`Last played`} value={formatWhen(data.lastPlayedAt)} />
        </dl>
      </Section>
      {data.live.length > 0 && (
        <Section label={t`Watching now`}>
          <ul className="flex flex-col gap-2">
            {data.live.map((session) => (
              <LiveRow key={session.sessionId} session={session} />
            ))}
          </ul>
        </Section>
      )}
      <Section label={t`Recent viewings`}>
        {data.recent.length === 0 ? (
          <p className="text-sm text-pearl-500">{t`No viewings yet.`}</p>
        ) : (
          <ul className="divide-y divide-noir-800">
            {data.recent.map((viewing) => (
              <RecentRow key={viewing.id} viewing={viewing} />
            ))}
          </ul>
        )}
      </Section>
      <Section label={t`Devices`}>
        {data.devices.length === 0 ? (
          <p className="text-sm text-pearl-500">{t`No devices recorded.`}</p>
        ) : (
          <ul className="divide-y divide-noir-800">
            {data.devices.map((device) => (
              <SeenRow
                key={device.label}
                name={device.label}
                plays={device.plays}
                firstSeen={device.firstSeen}
                lastSeen={device.lastSeen}
              />
            ))}
          </ul>
        )}
      </Section>
      <Section label={t`IP addresses`}>
        {data.addresses.length === 0 ? (
          <p className="text-sm text-pearl-500">{t`No addresses recorded.`}</p>
        ) : (
          <ul className="divide-y divide-noir-800">
            {data.addresses.map((address) => (
              <SeenRow
                key={address.ip}
                mono
                name={address.ip}
                plays={address.plays}
                firstSeen={address.firstSeen}
                lastSeen={address.lastSeen}
              />
            ))}
          </ul>
        )}
      </Section>
    </div>
  );
};

const PersonContent: React.FC<{ query: UseQueryResult<BloemActivityPerson> }> = ({ query }) => {
  if (query.data) return <PersonBody data={query.data} />;
  if (query.isError) {
    const missing = query.error instanceof VelvetSdkError && query.error.status === 404;
    return (
      <p role={missing ? 'status' : 'alert'} className="text-sm text-pearl-300">
        {missing ? t`No activity for this person` : t`Couldn’t load this person — try again`}
      </p>
    );
  }
  return (
    <p role="status" className="text-sm text-pearl-500">
      {t`Loading…`}
    </p>
  );
};

/**
 * One person's activity (Bloem) in a dialog, opened with `openPersonPanel`. It only queries while
 * open (enabled only then), so the 10 s refresh stops with it. Focus trap, Escape and the inert page behind come from
 * the shared ModalDialogShell.
 */
const PersonPanel: React.FC = () => {
  const digest = usePersonPanel();
  // Leaving the page (back/forward) closes the panel, so it doesn't reopen on the next page that mounts one.
  React.useEffect(() => closePersonPanel, []);
  const query = useQuery({ ...personQueryOptions(digest ?? ''), enabled: digest !== null });
  if (digest === null) return null;
  const data = query.data;
  const title = data ? personLabel(data) : t`Person`;
  return (
    <ModalDialogShell
      isOpen
      title={title}
      closeLabel={t`Close`}
      closeOnBackdropClick
      maxWidthClass="max-w-xl"
      onClose={closePersonPanel}
    >
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4 sm:px-6">
        <PersonContent key={digest} query={query} />
      </div>
    </ModalDialogShell>
  );
};

export default PersonPanel;
