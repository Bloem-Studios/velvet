import React, { useState } from 'react';
import { useLingui } from '@lingui/react';
import { t } from '@lingui/core/macro';
import { BellIcon } from '@heroicons/react/24/outline';
import { Link } from '@tanstack/react-router';
import { useMutation } from '@tanstack/react-query';
import ModalDialogShell from './ModalDialogShell';
import { useReleaseFollowing } from '../modules/user-data/useReleaseFollowing';
import { javdbActorId, updateReleaseFollowing } from '../modules/user-data/releaseFollowing';

export default function ReleaseFollowButton({
  libraryId,
  performerId,
  name,
  sourceActorId = '',
}: {
  libraryId: string;
  performerId: string;
  name: string;
  sourceActorId?: string;
}) {
  useLingui();
  const following = useReleaseFollowing();
  const follow = following.data?.follows.find(
    (item) => item.performerId === performerId && item.libraryId === libraryId
  );
  const [open, setOpen] = useState(false);
  const [source, setSource] = useState(sourceActorId);
  const id = javdbActorId(source);
  const change = useMutation({
    mutationFn: async (remove: boolean) =>
      updateReleaseFollowing(
        remove
          ? { operation: 'unfollow', followId: performerId }
          : { operation: 'follow', follow: { libraryId, performerId, sourceActorId: id! } },
        name
      ),
    onSuccess: async () => {
      await following.refetch();
      setOpen(false);
    },
  });
  return (
    <>
      <button
        type="button"
        aria-label={follow ? t`Following releases` : t`Follow releases`}
        aria-pressed={Boolean(follow)}
        disabled={following.isPending}
        onClick={() => {
          setSource(follow?.sourceActorId ?? sourceActorId);
          change.reset();
          setOpen(true);
        }}
        className="inline-flex min-h-[44px] shrink-0 items-center justify-center gap-2 rounded-md px-2 text-sm text-pearl-200 hover:bg-noir-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50"
      >
        <BellIcon
          aria-hidden="true"
          className={`h-5 w-5 ${follow ? 'fill-crimson-500 text-crimson-300' : ''}`}
        />
        <span className="hidden sm:inline">{follow ? t`Following` : t`Follow releases`}</span>
      </button>
      <ModalDialogShell
        isOpen={open}
        title={t`Follow releases`}
        subtitle={name}
        closeLabel={t`Close release following`}
        closeDisabled={change.isPending}
        onClose={() => setOpen(false)}
        maxWidthClass="max-w-lg"
      >
        <div className="px-4 py-5 sm:px-6">
          <p className="text-sm leading-6 text-pearl-300">{t`Follow this performer’s releases from JavDB separately from your favorites. Confirm that the source page belongs to this performer.`}</p>
          <p className="mt-3 text-sm text-pearl-400">
            {following.data &&
              (following.data.home === 'core'
                ? t`Saved with user-data. Checks run in the background about every six hours.`
                : t`Saved in this browser. Checks run while Velvet is open and visible.`)}
          </p>
          <label className="mt-5 block text-sm text-pearl-200">
            {t`JavDB performer URL or actor ID`}
            <input
              value={source}
              onChange={(event) => setSource(event.target.value)}
              disabled={change.isPending || Boolean(follow)}
              maxLength={200}
              placeholder="https://javdb.com/actors/…"
              className="mt-2 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-900 px-3 text-sm text-pearl-100 focus-visible:ring-2 focus-visible:ring-crimson-400"
            />
          </label>
          {id && (
            <a
              href={`https://javdb.com/actors/${id}`}
              target="_blank"
              rel="noreferrer"
              className="mt-2 inline-flex min-h-[44px] items-center text-sm text-crimson-300 underline underline-offset-4"
            >{t`Check this performer on JavDB`}</a>
          )}
          <p className="mt-2 text-sm text-pearl-500">{t`JavDB must be enabled in Plugins. Blocked or unavailable pages are retried later. This does not download media.`}</p>
          {(change.error ?? following.error) && (
            <p role="alert" className="mt-4 text-sm text-crimson-300">
              {(change.error ?? following.error)?.message}
            </p>
          )}
          <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
            <Link
              to="/releases"
              onClick={() => setOpen(false)}
              className="inline-flex min-h-[44px] items-center text-sm text-pearl-300 underline underline-offset-4"
            >{t`New releases`}</Link>
            <button
              type="button"
              disabled={change.isPending || !following.data || (!follow && !id)}
              onClick={() => change.mutate(Boolean(follow))}
              className="min-h-[44px] rounded-md bg-crimson-600 px-4 text-sm font-medium text-pearl-50 hover:bg-crimson-500 focus-visible:ring-2 focus-visible:ring-crimson-300 disabled:opacity-50"
            >
              {change.isPending ? t`Saving…` : follow ? t`Stop following` : t`Start following`}
            </button>
          </div>
        </div>
      </ModalDialogShell>
    </>
  );
}
