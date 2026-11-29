import React, { useEffect, useRef, useState } from 'react';
import { t } from '@lingui/core/macro';
import {
  accountSyncAvailable,
  accountSwitchNotice,
  accountSyncNotice,
  accountSyncEntries,
  accountUnconfirmed,
  accountUnconfirmedFor,
  flushAccountSync,
  recoverAccountSync,
} from '../../modules/user-data/accountSync';
import type { AccountSyncEntry } from '../../platform/velvet/offline/outbox';
import { migrateSettingsForAuthenticatedUser } from '../../platform/settings/settingsMigration';
import { migratePreferencesToCore } from '../../utils/userPreferences';

export default function AccountSyncSettings() {
  const [rows, setRows] = useState<AccountSyncEntry[]>([]);
  const [available, setAvailable] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState<ReturnType<typeof accountSyncNotice>>(null);
  const [switched, setSwitched] = useState(accountSwitchNotice);
  // Sampled with the rows, so the notice and the rows always say the same.
  const [unconfirmed, setUnconfirmed] = useState(accountUnconfirmed);
  const [busy, setBusy] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  // Each read of the journal is a sample; only the latest started one is shown, so a read
  // that answers late never replaces a newer one (or a cleared notice).
  const samples = useRef(0);
  useEffect(() => {
    let mounted = true;
    // Each change starts a new sample; an older sample that answers later is ignored, so a
    // cleared notice is never replaced by one read before the change that cleared it.
    const read = async () => {
      const sample = ++samples.current;
      try {
        const entries = await accountSyncEntries();
        if (mounted && sample === samples.current) {
          setRows(entries);
          setAvailable(accountSyncAvailable());
          setNotice(accountSyncNotice());
          setSwitched(accountSwitchNotice());
          setUnconfirmed(accountUnconfirmed());
        }
      } catch {
        if (mounted && sample === samples.current) {
          setRows([]);
          setAvailable(false);
          setError(t`Settings sync could not be read. Please try again.`);
        }
      }
    };
    const refresh = () => {
      void read();
    };
    const online = () => {
      void flushAccountSync()
        .catch(() => {})
        .finally(refresh);
    };
    window.addEventListener('velvet-account-sync', refresh);
    window.addEventListener('online', online);
    const timer = window.setInterval(online, 30_000);
    refresh();
    return () => {
      mounted = false;
      clearInterval(timer);
      window.removeEventListener('velvet-account-sync', refresh);
      window.removeEventListener('online', online);
    };
  }, []);
  const perform = async (operation: () => Promise<unknown>) => {
    if (busy) return;
    const opener = document.activeElement;
    setBusy(true);
    setError('');
    try {
      await operation();
      const sample = ++samples.current;
      const entries = await accountSyncEntries();
      if (sample === samples.current) setRows(entries);
    } catch {
      setError(t`Settings sync could not finish. Review the status before trying again.`);
    } finally {
      setBusy(false);
      requestAnimationFrame(() => {
        if (
          opener &&
          !opener.isConnected &&
          (!document.activeElement || document.activeElement === document.body)
        )
          heading.current?.focus();
      });
    }
  };
  const button =
    'min-h-[44px] rounded-lg border border-noir-700 px-3 py-2 text-sm text-pearl-100 focus-visible:outline focus-visible:outline-2 focus-visible:outline-crimson-400';
  return (
    <section className="space-y-2" aria-labelledby="account-sync-heading">
      <h3
        ref={heading}
        tabIndex={-1}
        id="account-sync-heading"
        className="px-1 text-sm font-medium text-pearl-300"
      >{t`Settings sync`}</h3>
      <div className="space-y-3 rounded-lg border border-noir-700 bg-noir-850 p-4" aria-busy={busy}>
        <p className="text-sm text-pearl-300">
          {available
            ? rows.length
              ? t`Changes are stored on this device until the server accepts them.`
              : t`No pending settings changes.`
            : t`Offline settings sync needs an enabled server storage provider and current permission.`}
        </p>
        <p className="text-xs text-pearl-500">{t`Browser-only collections stay local. Signing in does not upload them.`}</p>
        {switched && (
          <p role="alert" className="text-sm text-red-300">
            {t`Changes made as the previous account were not saved, because another account is now signed in in this browser.`}
          </p>
        )}
        {(notice || unconfirmed) && (
          <p role="alert" className="text-sm text-red-300">
            {notice === 'not_saved'
              ? t`This settings change could not be saved. Check storage and permissions, then try again.`
              : unconfirmed
                ? t`This account could not be confirmed with the server. The change is kept and will be tried again later.`
                : t`Your change is saved on this device and is waiting to sync.`}
          </p>
        )}
        {error && (
          <p role="alert" className="text-sm text-red-300">
            {error}
          </p>
        )}
        {rows.map((row) => (
          <div key={row.id} className="space-y-2 border-t border-noir-700 pt-3">
            <p className="text-sm text-pearl-100">
              {row.target.id === 'visual'
                ? t`Display settings`
                : row.target.id === 'preferences'
                  ? t`Preferences`
                  : t`Account change`}
            </p>
            <p className="text-sm text-pearl-400">
              {row.quarantined
                ? t`This device can’t apply this stored change. Update the app, or discard it.`
                : row.state === 'conflict'
                  ? t`The server has another change. Choose which version to keep.`
                  : row.state === 'blocked'
                    ? t`The server rejected this change. Check your account or permissions before retrying.`
                    : row.state === 'expired'
                      ? t`This unsent change expired. Discard it and make a new change.`
                      : accountUnconfirmedFor(row.target)
                        ? t`This account could not be confirmed with the server. The change is kept and will be tried again later.`
                        : t`Waiting to sync.`}
            </p>
            <div className="flex flex-wrap gap-2">
              {row.state === 'conflict' ? (
                <>
                  <button
                    className={button}
                    aria-disabled={busy}
                    onClick={() => void perform(() => recoverAccountSync(row.id, 'keepLocal'))}
                  >{t`Keep this device’s change`}</button>
                  <button
                    className={button}
                    aria-disabled={busy}
                    onClick={() => void perform(() => recoverAccountSync(row.id, 'useServer'))}
                  >{t`Use server version`}</button>
                </>
              ) : (
                row.state !== 'expired' &&
                row.state !== 'sending' &&
                !row.quarantined && (
                  <button
                    className={button}
                    aria-disabled={busy}
                    onClick={() => void perform(() => recoverAccountSync(row.id, 'retry'))}
                  >{t`Retry`}</button>
                )
              )}
              {row.state !== 'sending' && (
                <button
                  className={button}
                  aria-disabled={busy}
                  onClick={() => void perform(() => recoverAccountSync(row.id, 'discard'))}
                >{t`Discard device change`}</button>
              )}
            </div>
          </div>
        ))}
        {available && (
          <button
            className={button}
            aria-disabled={busy}
            onClick={() =>
              void perform(async () => {
                await migrateSettingsForAuthenticatedUser();
                await migratePreferencesToCore();
              })
            }
          >{t`Import browser settings when server settings are empty`}</button>
        )}
      </div>
    </section>
  );
}
