import { accountEpoch, captureAccount, subscribeAccountEpoch } from '../user-data/accountState';
import { subscribeAccountChanges } from '../user-data/accountBuckets';

/**
 * Problem reports belong to the account that is signed in now. Whenever it stops
 * being that account (a sign-out, another account here or in another tab, a re-session, or Core
 * refusing a request as not this account's), everything a report could carry is dropped: the
 * diagnostics rings, an open report sheet with its draft and screenshot, the report status, and
 * every problem-report query. Listeners run synchronously.
 *
 * Whose output is it? Work Velvet starts names the account epoch it started in (the SDK transport
 * and the playback session manager tag what they report), so it is attributed exactly. Untagged
 * output (console warnings and errors, uncaught errors, unhandled rejections) cannot be: a timer
 * or promise of the old account can fire at any time after a change, and no delay makes it the
 * new account's. So once an account this page knew has ended, untagged output is not captured
 * again until the page loads anew. The first sign-in of a page load ends no account and keeps it.
 */

const listeners = new Set<() => void>();
let untaggedClosed = false;
let retirements = 0;
let installed = false;

/** Drops what belonged to the account that is no longer signed in here. */
export function retireProblemReportAccount(): void {
  retirements++;
  // The account ending is still the one captured now (the epoch moves before the account does).
  if (captureAccount().subject !== null) untaggedClosed = true;
  for (const listener of [...listeners]) {
    try {
      listener();
    } catch {
      // One listener never stops the others.
    }
  }
}

/** How many times an account has been retired here: what was made before a change is spent. */
export const problemReportRetirements = (): number => retirements;

/** Calls listener whenever the account is retired; returns the unsubscribe. */
export function onProblemReportAccountRetired(listener: () => void): () => void {
  installProblemReportAccountWatch();
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** Watches every way the signed-in account can end. Idempotent. */
export function installProblemReportAccountWatch(): void {
  if (installed || typeof window === 'undefined') return;
  installed = true;
  subscribeAccountEpoch(retireProblemReportAccount);
  subscribeAccountChanges(retireProblemReportAccount);
  window.addEventListener('velvet-account-denied', retireProblemReportAccount);
}

/**
 * Whether output written now can be attributed to the account signed in now: the account is
 * known and settled, and the output is either tagged with the epoch it started in (which must
 * still be current) or untagged on a page where no known account has ended yet.
 */
export function attributableToCurrentAccount(epoch?: number): boolean {
  if (!captureAccount().settled) return false;
  if (epoch !== undefined) return epoch === accountEpoch();
  return !untaggedClosed;
}

/** Forgets that an account ended (tests: a fresh page load). */
export function resetProblemReportAccountWatch(): void {
  untaggedClosed = false;
}
