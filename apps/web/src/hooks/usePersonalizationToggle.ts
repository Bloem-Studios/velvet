import { useCallback, useRef, useState } from 'react';
import { t } from '@lingui/core/macro';

import { useSessionAuth } from '../app/context/SessionAuthProvider';
import { useSettings } from '../app/context/SettingsProvider';
import { checkPersonalizationPin } from '../platform/velvet/personalizationPinSdk';
import { VelvetSdkError } from '../platform/velvet/sdkTransport';
import { AccountChangedError } from '../modules/user-data/accountSync';
import {
  capturePersonalizationAccount,
  learnPersonalizationPinRequired,
  personalizationAccountCurrent,
  type PersonalizationAccount,
} from '../utils/userPreferences';

// The one way any control switches personalization back on. Switching off is
// immediate. Switching on reads the deployment's personalization PIN status first and prompts only
// when Core answers `required: true`; it switches on only after `required: false` or a verified
// `valid: true`. Every other answer (a malformed body, an unexpected status, 401, 429, a network
// failure) leaves the mode unchanged and shows the error.

export interface PersonalizationToggle {
  enabled: boolean;
  isBusy: boolean;
  isPromptOpen: boolean;
  error: string;
  toggle: () => Promise<void>;
  submitPin: (pin: string) => Promise<void>;
  reset: () => void;
}

const rateLimitedMessage = (retryAfterMs?: number): string => {
  const minutes = Math.max(1, Math.ceil((retryAfterMs ?? 60_000) / 60_000));
  return minutes === 1
    ? t`Too many incorrect PINs. Try again in a minute.`
    : t`Too many incorrect PINs. Try again in ${minutes} minutes.`;
};

const failureMessage = (error: unknown): string => {
  if (error instanceof VelvetSdkError) {
    if (error.status === 401) return t`Sign in again to turn personalization back on.`;
    if (error.status === 429) return rateLimitedMessage(error.retryAfterMs);
    return t`Couldn’t check your PIN. Try again.`;
  }
  // The SDK transport wraps a failed fetch (a TypeError) as its cause.
  if (error instanceof TypeError || (error instanceof Error && error.cause instanceof TypeError))
    return t`Couldn’t reach the server. Check your connection and try again.`;
  return t`Couldn’t check your PIN. Try again.`;
};

export const usePersonalizationToggle = (): PersonalizationToggle => {
  const { isAuthenticated } = useSessionAuth();
  const { recommendationMode, setRecommendationMode } = useSettings();
  const [isBusy, setIsBusy] = useState(false);
  const [isPromptOpen, setIsPromptOpen] = useState(false);
  const [error, setError] = useState('');
  const busy = useRef(false);

  // The account the open prompt was opened for: its answer counts only for that account.
  const promptAccount = useRef<PersonalizationAccount | null>(null);

  const run = useCallback(async (work: () => Promise<void>) => {
    if (busy.current) return;
    busy.current = true;
    setIsBusy(true);
    setError('');
    try {
      await work();
    } catch (failure) {
      if (failure instanceof AccountChangedError) {
        // Another account (or signed-out use) is current now: the check's answer is dropped and
        // nothing is unlocked or switched for anyone.
        promptAccount.current = null;
        setIsPromptOpen(false);
      } else setError(failureMessage(failure));
    } finally {
      busy.current = false;
      setIsBusy(false);
    }
  }, []);

  // Only here, after `valid: true` or Core's answer that no PIN is required, is the "on" mode
  // written for the account the check was made for (refused with AccountChangedError unless it is
  // still the one signed in), and this device unlocked for that account once the write is
  // stored, inside that account's ordered preference queue.
  const switchOn = useCallback(
    async (account: PersonalizationAccount) => {
      await setRecommendationMode(isAuthenticated ? 'account' : 'local', account, {
        unlockPersonalization: true,
      });
      promptAccount.current = null;
      setIsPromptOpen(false);
    },
    [isAuthenticated, setRecommendationMode]
  );

  const toggle = useCallback(async () => {
    if (recommendationMode !== 'off') {
      promptAccount.current = null;
      setIsPromptOpen(false);
      setError('');
      await setRecommendationMode('off');
      return;
    }
    const account = capturePersonalizationAccount();
    await run(async () => {
      if (await learnPersonalizationPinRequired(account)) {
        promptAccount.current = account;
        setIsPromptOpen(true);
      } else await switchOn(account);
    });
  }, [recommendationMode, run, setRecommendationMode, switchOn]);

  const submitPin = useCallback(
    (pin: string) => {
      const account = promptAccount.current ?? capturePersonalizationAccount();
      return run(async () => {
        if (!personalizationAccountCurrent(account)) throw new AccountChangedError();
        const check = await checkPersonalizationPin(pin.trim());
        if (!personalizationAccountCurrent(account)) throw new AccountChangedError();
        if (check.outcome === 'valid') return switchOn(account);
        if (check.outcome === 'invalid') return setError(t`Incorrect PIN. Please try again.`);
        if (check.outcome === 'rateLimited')
          return setError(rateLimitedMessage(check.retryAfterMs));
        // The PIN was removed while prompting: switch on only once Core says none is required.
        if (await learnPersonalizationPinRequired(account))
          setError(t`Couldn’t check your PIN. Try again.`);
        else await switchOn(account);
      });
    },
    [run, switchOn]
  );

  const reset = useCallback(() => {
    promptAccount.current = null;
    setIsPromptOpen(false);
    setError('');
  }, []);

  return {
    enabled: recommendationMode !== 'off',
    isBusy,
    isPromptOpen,
    error,
    toggle,
    submitPin,
    reset,
  };
};
