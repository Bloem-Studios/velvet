import React, { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';
import { ArrowTopRightOnSquareIcon } from '@heroicons/react/24/outline';
import {
  createExternalPlayback,
  listPlaybackTargets,
  listExternalPlayback,
  revokeExternalPlayback,
  type ExternalPlayback,
  type ExternalPlaybackRequest,
  type PlaybackTarget,
} from '../platform/velvet/externalPlaybackSdk';
import { VelvetSdkError } from '../platform/velvet/sdkTransport';
import { queryKeys } from '../platform/query/keys';

interface ExternalPlaybackActionsProps {
  sceneId: string;
  viewerId: string;
  selection: Omit<ExternalPlaybackRequest, 'targetId'>;
  vrSelection?: Omit<ExternalPlaybackRequest, 'targetId'>;
}

const actionClass =
  'inline-flex min-h-[44px] items-center justify-center gap-2 rounded-md border border-noir-700 px-3 text-sm text-pearl-200 transition-colors hover:bg-noir-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:cursor-wait disabled:opacity-50';

// Mount with a scene/rendition/viewer key. Completed grants deliberately outlive
// this component: handing off to a native player may unload the browser page.
export default function ExternalPlaybackActions({
  sceneId,
  viewerId,
  selection,
  vrSelection,
}: ExternalPlaybackActionsProps) {
  const targets = useQuery({
    queryKey: queryKeys.playbackTargets(viewerId),
    queryFn: ({ signal }) => listPlaybackTargets(signal),
    staleTime: 0,
    retry: false,
  });
  const [active, setActive] = useState<{ grant: ExternalPlayback; target: PlaybackTarget } | null>(
    null
  );
  const owned = useQuery({
    queryKey: queryKeys.externalPlayback(viewerId),
    queryFn: ({ signal }) => listExternalPlayback(signal),
    staleTime: 0,
    retry: false,
  });
  const [busy, setBusy] = useState<'launch' | 'stop' | null>(null);
  const [message, setMessage] = useState('');
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    if (!active) return;
    const timer = window.setTimeout(
      () => {
        setActive(null);
        setMessage(t`The playback link expired. Choose Play again, or use Web playback.`);
      },
      Math.max(0, Date.parse(active.grant.expiresAt) - Date.now())
    );
    return () => window.clearTimeout(timer);
  }, [active]);

  const launch = async (
    target: PlaybackTarget,
    request: Omit<ExternalPlaybackRequest, 'targetId'> = selection
  ) => {
    if (busy) return;
    setBusy('launch');
    setMessage('');
    try {
      const grant = await createExternalPlayback(sceneId, { ...request, targetId: target.id });
      if (!mounted.current) {
        // A grant that was never presented to the viewer cannot be used.
        await revokeExternalPlayback(grant.id);
        return;
      }
      setActive({ grant, target });
      void owned.refetch();
    } catch {
      if (mounted.current)
        setMessage(t`Could not prepare external playback. Use Web playback, or try again.`);
    } finally {
      if (mounted.current) setBusy(null);
    }
  };

  const stop = async () => {
    if (busy) return;
    setBusy('stop');
    setMessage('');
    try {
      const grants = await listExternalPlayback();
      const ids = new Set(grants.map((grant) => grant.id));
      if (active) ids.add(active.grant.id);
      await Promise.all(
        [...ids].map(async (id) => {
          try {
            await revokeExternalPlayback(id);
          } catch (error) {
            if (!(error instanceof VelvetSdkError && error.status === 404)) throw error;
          }
        })
      );
      if (mounted.current) setActive(null);
    } catch {
      if (mounted.current)
        setMessage(
          t`Could not stop external playback. Try again; the link will expire automatically.`
        );
    } finally {
      if (mounted.current) {
        await owned.refetch();
        setBusy(null);
      }
    }
  };

  const hasOwned = Boolean(owned.data?.length);
  if (!active && !hasOwned && !targets.data?.length && !message) return null;
  return (
    <div className="mt-4 space-y-2" aria-label={t`External playback`}>
      <div className="flex flex-wrap items-center gap-2">
        {active ? (
          <>
            <a
              href={active.grant.launchUrl}
              rel="noreferrer"
              referrerPolicy="no-referrer"
              className={actionClass}
            >
              <ArrowTopRightOnSquareIcon className="h-4 w-4" aria-hidden="true" />
              {t`Open ${active.target.name}`}
            </a>
          </>
        ) : (
          targets.data?.map((target) => (
            <React.Fragment key={target.id}>
              <button
                type="button"
                onClick={() => launch(target)}
                disabled={Boolean(busy)}
                className={actionClass}
              >
                <ArrowTopRightOnSquareIcon className="h-4 w-4" aria-hidden="true" />
                {t`Play in ${target.name}`}
              </button>
              {vrSelection && (
                <button
                  type="button"
                  onClick={() => launch(target, vrSelection)}
                  disabled={Boolean(busy)}
                  className={actionClass}
                >
                  <ArrowTopRightOnSquareIcon className="h-4 w-4" aria-hidden="true" />
                  {t`Play VR in ${target.name}`}
                </button>
              )}
            </React.Fragment>
          ))
        )}
        {(active || hasOwned) && (
          <button type="button" onClick={stop} disabled={Boolean(busy)} className={actionClass}>
            {(owned.data?.length ?? 0) > 1
              ? t`Stop all external playback`
              : t`Stop external playback`}
          </button>
        )}
      </div>
      {busy && (
        <p role="status" className="text-sm text-pearl-400">
          {busy === 'stop' ? t`Stopping external playback…` : t`Preparing external playback…`}
        </p>
      )}
      {active && (
        <p className="max-w-prose text-sm text-pearl-400">{t`Open the player to continue. If it does not launch, you can still play here in Velvet.`}</p>
      )}
      {message && (
        <p role="alert" className="max-w-prose text-sm text-pearl-300">
          {message}
        </p>
      )}
    </div>
  );
}
