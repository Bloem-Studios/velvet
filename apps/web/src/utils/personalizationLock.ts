import { accountStorageKey } from '../modules/user-data/accountBuckets';
import type { RecommendationMode } from './userPreferences';

// The device-local personalization lock, as one order-independent
// rule over two device-local records per account bucket (signed-out use under the base key):
//
//   shown mode = the account's stored mode, except "off" when the stored mode is on, a PIN is
//   required or not known to be unneeded, and this device is not unlocked.
//
// - `personalizationPinRequired`: Core's latest PIN status for that account. Unknown counts as
//   required (fail closed) until the status is learned; known not required, sync wins as before.
//   Signed-out use cannot ask Core, so it uses the status any account last learned on this device
//   (the PIN is deployment-wide).
// - `personalizationUnlocked`: set only by the personalization switch, after `valid: true` (or
//   `required: false`), for the account that started the check, once its "on" write has been
//   stored (userPreferences.ts). Cleared by ANY observed "off" of that account: switching off on
//   this device, or any account document read or acknowledged with mode "off", from any path or
//   tab. No clocks, no document fingerprints: a replayed or stale "off" relocks too, which at worst
//   asks for the PIN once more (fail closed).
//
// The account's document is never rewritten by the lock: only this device's shown mode differs.
// The records live in this browser's localStorage, beside the other per-account preferences, so
// other tabs see them through the storage event and reloads keep them.

const UNLOCKED_KEY = 'personalizationUnlocked';
const PIN_REQUIRED_KEY = 'personalizationPinRequired';
const LAST_PIN_REQUIRED_KEY = 'personalizationPinRequiredLast';

const read = (key: string): string | null => {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
};
const write = (key: string, value: string | null): void => {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // A browser that refuses storage keeps no unlock: it shows personalization off while a PIN may
    // be required, which is the fail-closed answer.
  }
};

const parseStatus = (value: string | null): boolean | null =>
  value === 'true' ? true : value === 'false' ? false : null;

/** Core's last PIN status for an account bucket on this device; null while not known. */
export const personalizationPinRequiredFor = (digest: string | null): boolean | null =>
  digest === null
    ? parseStatus(read(LAST_PIN_REQUIRED_KEY))
    : parseStatus(read(accountStorageKey(PIN_REQUIRED_KEY, digest)));

/** Records Core's PIN status for an account bucket; true when what this device shows may change. */
export const recordPersonalizationPinRequired = (
  digest: string | null,
  required: boolean
): boolean => {
  const changed = personalizationPinRequiredFor(digest) !== required;
  if (digest !== null) write(accountStorageKey(PIN_REQUIRED_KEY, digest), String(required));
  write(LAST_PIN_REQUIRED_KEY, String(required));
  return changed;
};

/** Whether this device is unlocked for an account. */
export const personalizationUnlocked = (digest: string | null): boolean =>
  read(accountStorageKey(UNLOCKED_KEY, digest)) === 'unlocked';

/** Unlocks this device for an account. Only the personalization switch's "on" write calls it. */
export const unlockPersonalizationFor = (digest: string | null): void =>
  write(accountStorageKey(UNLOCKED_KEY, digest), 'unlocked');

/** An account mode was observed (read, acknowledged or changed here): any "off" relocks. */
export const observePersonalizationMode = (
  digest: string | null,
  mode: RecommendationMode
): void => {
  if (mode === 'off') write(accountStorageKey(UNLOCKED_KEY, digest), null);
};

/** The mode this device shows for an account's stored mode (the rule above). Never writes. */
export const shownMode = (digest: string | null, stored: RecommendationMode): RecommendationMode =>
  stored !== 'off' &&
  personalizationPinRequiredFor(digest) !== false &&
  !personalizationUnlocked(digest)
    ? 'off'
    : stored;
