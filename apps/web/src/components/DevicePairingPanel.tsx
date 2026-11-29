import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { CheckIcon, LinkIcon, TvIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

import { getFormattingLocale } from '../i18n/formattingLocale';
import {
  deviceCredentialFailure,
  type DevicePairingCode,
} from '../platform/query/deviceTokenQueryOptions';
import { queryKeys } from '../platform/query/keys';
import {
  approveQuickConnect,
  createDevicePairingCode,
  revokeAllDeviceCredentials,
} from '../platform/velvet/deviceCredentialsSdk';

// Settings → Devices: pair a Jellyfin app with a one-time code, approve the
// QuickConnect code a TV shows, and sign every player out. The code and the approval belong to
// the signed-in viewer only; other accounts' players are under Administration.

const QUICK_CONNECT_DIGITS = 6;

const formatTime = (iso: string) =>
  new Intl.DateTimeFormat(getFormattingLocale(), { hour: 'numeric', minute: '2-digit' }).format(
    new Date(iso)
  );

const panelClass = 'bg-noir-850 rounded-lg border border-noir-700 p-4 space-y-3';
const buttonClass =
  'px-3 py-2 bg-pearl-100 hover:bg-white disabled:bg-noir-700 disabled:text-pearl-600 text-noir-900 text-sm font-medium rounded-md inline-flex items-center gap-1.5 transition-colors duration-150';
const quietButtonClass =
  'py-2 px-3 bg-noir-700 hover:bg-noir-600 rounded-md text-sm text-pearl-300 transition-colors duration-150';

const failureMessage = (error: unknown, fallback: string) => {
  switch (deviceCredentialFailure(error)) {
    case 'pairingLimit':
      return t`You already have several unused pairing codes. Use one, or wait for them to expire.`;
    case 'codeNotFound':
      return t`No device is waiting with this code. Check the code on the device, or start again there.`;
    case 'rateLimited':
      return t`Too many attempts just now. Try again later.`;
    case 'unavailable':
      return t`Device sign-in is not set up on this server.`;
    default:
      return fallback;
  }
};

const DevicePairingPanel: React.FC = () => {
  const queryClient = useQueryClient();
  const refreshDevices = () =>
    queryClient.invalidateQueries({ queryKey: queryKeys.deviceTokens() });
  const serverUrl = `${window.location.origin}/jellyfin`;

  const [pairingCode, setPairingCode] = useState<DevicePairingCode | null>(null);
  const [pairingError, setPairingError] = useState<string | null>(null);
  const pairing = useMutation({
    mutationFn: () => createDevicePairingCode(),
    onMutate: () => setPairingError(null),
    onSuccess: (code) => setPairingCode(code),
    onError: (error) =>
      setPairingError(failureMessage(error, t`Couldn’t make a pairing code — try again`)),
  });

  const [tvCode, setTvCode] = useState('');
  const [approval, setApproval] = useState<string | null>(null);
  const [approvalError, setApprovalError] = useState<string | null>(null);
  const digits = tvCode.replace(/\D/g, '');
  const approve = useMutation({
    mutationFn: () => approveQuickConnect(digits),
    onMutate: () => {
      setApproval(null);
      setApprovalError(null);
    },
    onSuccess: async (approved) => {
      const name = approved.deviceName || approved.clientName;
      setApproval(
        name ? t`Approved ${name}. It signs in by itself in a moment.` : t`Device approved.`
      );
      setTvCode('');
      await refreshDevices();
    },
    onError: (error) =>
      setApprovalError(failureMessage(error, t`Couldn’t approve the code — try again`)),
  });

  const [confirmSignOut, setConfirmSignOut] = useState(false);
  const [signOutMessage, setSignOutMessage] = useState<string | null>(null);
  const signOut = useMutation({
    mutationFn: () => revokeAllDeviceCredentials(),
    onMutate: () => setSignOutMessage(null),
    onSuccess: async () => {
      setConfirmSignOut(false);
      setSignOutMessage(t`Every media player was signed out.`);
      await refreshDevices();
    },
    onError: (error) =>
      setSignOutMessage(failureMessage(error, t`Couldn’t sign the devices out — try again`)),
  });

  return (
    <div className="space-y-3">
      <section className={panelClass} aria-labelledby="pair-device-heading">
        <div className="flex items-start gap-3">
          <LinkIcon className="h-5 w-5 text-pearl-400 mt-0.5" aria-hidden="true" />
          <div className="space-y-1">
            <h4 id="pair-device-heading" className="text-sm font-medium text-pearl-100">
              {t`Pair a device`}
            </h4>
            <p className="text-xs text-pearl-500">
              {t`In a Jellyfin app, add this server, then sign in with any username and this code as the password.`}
            </p>
            <p className="text-xs text-pearl-500">
              {t`Server address`}{' '}
              <code className="bg-noir-800 px-1.5 py-0.5 rounded text-pearl-300 font-mono text-[11px]">
                {serverUrl}
              </code>
            </p>
          </div>
        </div>
        {pairingError && (
          <p role="alert" className="text-sm text-crimson-300">
            {pairingError}
          </p>
        )}
        {pairingCode ? (
          <div role="status" aria-live="polite" className="bg-noir-900/80 rounded-md p-4 space-y-2">
            <code className="block text-xl text-emerald-400 font-mono font-semibold tracking-widest">
              {pairingCode.code}
            </code>
            <p className="text-xs text-pearl-400">
              {t`Works once, until ${formatTime(pairingCode.expiresAt)}. You won’t see it again.`}
            </p>
            <button type="button" className={quietButtonClass} onClick={() => setPairingCode(null)}>
              {t`Done`}
            </button>
          </div>
        ) : (
          <button
            type="button"
            className={buttonClass}
            disabled={pairing.isPending}
            onClick={() => pairing.mutate()}
          >
            {pairing.isPending ? t`Making a code…` : t`Show a pairing code`}
          </button>
        )}
      </section>

      <section className={panelClass} aria-labelledby="approve-tv-heading">
        <div className="flex items-start gap-3">
          <TvIcon className="h-5 w-5 text-pearl-400 mt-0.5" aria-hidden="true" />
          <div className="space-y-1">
            <h4 id="approve-tv-heading" className="text-sm font-medium text-pearl-100">
              {t`Approve a TV code`}
            </h4>
            <p className="text-xs text-pearl-500">
              {t`Choose Quick Connect on the device, then enter the six-digit code it shows.`}
            </p>
          </div>
        </div>
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            if (digits.length === QUICK_CONNECT_DIGITS) approve.mutate();
          }}
        >
          <input
            type="text"
            inputMode="numeric"
            autoComplete="one-time-code"
            maxLength={9}
            value={tvCode}
            onChange={(event) => setTvCode(event.target.value)}
            placeholder="123456"
            aria-label={t`Six-digit code`}
            className="w-36 bg-noir-900 border border-noir-700 rounded-md px-3 py-2 text-sm font-mono tracking-widest text-pearl-100 placeholder-pearl-600 focus:outline-none focus:border-pearl-600"
          />
          <button
            type="submit"
            className={buttonClass}
            disabled={digits.length !== QUICK_CONNECT_DIGITS || approve.isPending}
          >
            <CheckIcon className="h-4 w-4" aria-hidden="true" />
            {t`Approve`}
          </button>
        </form>
        {approval && (
          <p role="status" className="text-sm text-emerald-400">
            {approval}
          </p>
        )}
        {approvalError && (
          <p role="alert" className="text-sm text-crimson-300">
            {approvalError}
          </p>
        )}
      </section>

      <div className="flex flex-wrap items-center gap-2">
        {confirmSignOut ? (
          <>
            <span className="text-sm text-pearl-300">
              {t`Sign every media player out? Each one has to be paired again.`}
            </span>
            <button
              type="button"
              className="px-2.5 py-1 bg-crimson-600 hover:bg-crimson-500 text-pearl-50 text-xs font-medium rounded"
              disabled={signOut.isPending}
              onClick={() => signOut.mutate()}
            >
              {t`Sign out all`}
            </button>
            <button
              type="button"
              className="px-2.5 py-1 bg-noir-600 hover:bg-noir-500 text-pearl-300 text-xs rounded"
              onClick={() => setConfirmSignOut(false)}
            >
              {t`Cancel`}
            </button>
          </>
        ) : (
          <button
            type="button"
            className={quietButtonClass}
            onClick={() => setConfirmSignOut(true)}
          >
            {t`Sign out everywhere`}
          </button>
        )}
        {signOutMessage && (
          <span role="status" className="text-sm text-pearl-400">
            {signOutMessage}
          </span>
        )}
      </div>
    </div>
  );
};

export default DevicePairingPanel;
