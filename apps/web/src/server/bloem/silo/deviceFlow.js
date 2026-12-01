import crypto from 'node:crypto';

import { openSecret, randomToken, sealSecret, sha256b64url } from './crypto.js';
import { SiloTokenStoreError } from './tokenStore.js';

// Bloem: Silo's device-code sign-in (tvOS, Android TV, Roku) for the Silo client apps, kept in the gateway's
// Valkey. Contract: silo-server internal/auth/device_login.go (10 minute requests, an 8-character user code typed
// as XXXX-XXXX, statuses pending → approved → consumed, or denied / expired).
//
// - start: a request keyed by the SHA-256 of its device code (the device's secret) and found again by the
//   SHA-256 of its normalized user code (what a person types on /activate).
// - approve (activate.js, as the signed-in browser user): one browser wins the request (a set-if-absent claim),
//   then it stores the account and the app password Core made for the device, sealed with the token key.
// - poll: the first poll after approval claims the request once and gets the account and app password back (the
//   caller issues the tokens); later polls see `consumed`.
// Keys hold hashes only; the user code is never stored in the clear.

export const DEVICE_FLOW_TTL_SECONDS = 10 * 60;
export const DEVICE_POLL_INTERVAL_SECONDS = 5;
// Decided requests stay readable a little longer so a slow device still sees approved/denied, not 404.
const RECORD_TTL_SECONDS = DEVICE_FLOW_TTL_SECONDS + 5 * 60;
const PREFIX = 'bloem:silo:device:';
// Silo's alphabet: no 0/O, 1/I.
const USER_CODE_ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
const USER_CODE_LENGTH = 8;
const DEVICE_CODE = /^[A-Za-z0-9_-]{43}$/;

const ADJECTIVES = Object.freeze([
  'amber',
  'bright',
  'calm',
  'deep',
  'early',
  'gentle',
  'golden',
  'hidden',
  'lucky',
  'mellow',
  'quiet',
  'rapid',
  'silver',
  'velvet',
  'warm',
  'wild',
]);
const NOUNS = Object.freeze([
  'brook',
  'cedar',
  'comet',
  'dune',
  'ember',
  'falcon',
  'harbor',
  'lantern',
  'maple',
  'meadow',
  'orchid',
  'otter',
  'pebble',
  'river',
  'sparrow',
  'willow',
]);

const pick = (list) => list[crypto.randomInt(list.length)];

/** XXXX-XXXX from Silo's alphabet. */
export function randomUserCode() {
  let code = '';
  for (let i = 0; i < USER_CODE_LENGTH; i += 1)
    code += USER_CODE_ALPHABET[crypto.randomInt(USER_CODE_ALPHABET.length)];
  return `${code.slice(0, 4)}-${code.slice(4)}`;
}

/** What a person typed, folded to the code's 8 characters, or null when it cannot be one. */
export function normalizeUserCode(value) {
  if (typeof value !== 'string' || value.length > 64) return null;
  const folded = value.toUpperCase().replace(/[\s-]/g, '');
  if (folded.length !== USER_CODE_LENGTH) return null;
  for (const character of folded) if (!USER_CODE_ALPHABET.includes(character)) return null;
  return folded;
}

/** The code as shown: XXXX-XXXX. */
export const formatUserCode = (normalized) => `${normalized.slice(0, 4)}-${normalized.slice(4)}`;

export function createDeviceFlowStore({ store, tokenKey, now = () => Date.now() }) {
  if (!store || typeof store.setIfAbsent !== 'function' || typeof store.getStrict !== 'function') {
    throw new TypeError('createDeviceFlowStore needs a store with setIfAbsent and getStrict');
  }
  const keys = {
    request: (deviceHash) => `${PREFIX}request:${deviceHash}`,
    userCode: (normalized) => `${PREFIX}user-code:${sha256b64url(normalized)}`,
    decided: (deviceHash) => `${PREFIX}decided:${deviceHash}`,
    consumed: (deviceHash) => `${PREFIX}consumed:${deviceHash}`,
  };

  async function read(key) {
    try {
      return await store.getStrict(key);
    } catch {
      throw new SiloTokenStoreError('read_failed');
    }
  }

  async function put(key, value, ttlSeconds) {
    let ok;
    try {
      ok = await store.set(key, value, ttlSeconds);
    } catch {
      ok = false;
    }
    if (ok === false) throw new SiloTokenStoreError('write_failed');
  }

  async function claim(key, ttlSeconds) {
    try {
      return (await store.setIfAbsent(key, '1', ttlSeconds)) === true;
    } catch {
      throw new SiloTokenStoreError('claim_failed');
    }
  }

  async function release(key) {
    try {
      await store.del(key);
    } catch {
      // The claim expires with the request.
    }
  }

  const isExpired = (record) => !(Number(record.expiresAt) > now());
  const ttlLeft = (record) =>
    Math.max(
      1,
      Math.ceil((Number(record.expiresAt) - now()) / 1000) +
        (RECORD_TTL_SECONDS - DEVICE_FLOW_TTL_SECONDS)
    );

  /** The request a typed user code names: `{deviceHash, record}`, or null (unknown or malformed). */
  async function findByUserCode(typed) {
    const normalized = normalizeUserCode(typed);
    if (!normalized) return null;
    const pointer = await read(keys.userCode(normalized));
    const deviceHash = typeof pointer?.deviceHash === 'string' ? pointer.deviceHash : null;
    if (!deviceHash) return null;
    const record = await read(keys.request(deviceHash));
    return record ? { deviceHash, record, userCode: formatUserCode(normalized) } : null;
  }

  /** The status a person or device sees: the stored one, or `expired` once a pending request ran out. */
  const statusOf = (record) =>
    record.status === 'pending' && isExpired(record) ? 'expired' : record.status;

  return {
    /** A new pending request: `{deviceCode, userCode, matchCode, expiresAt}` (expiresAt in ms). */
    async start({ deviceName, devicePlatform, clientPurpose }) {
      const deviceCode = randomToken();
      const deviceHash = sha256b64url(deviceCode);
      const expiresAt = now() + DEVICE_FLOW_TTL_SECONDS * 1000;
      const matchCode = `${pick(ADJECTIVES)} ${pick(NOUNS)}`;
      // A user code is unique among live requests: retry the rare collision.
      let userCode = null;
      for (let attempt = 0; attempt < 5 && !userCode; attempt += 1) {
        const candidate = randomUserCode();
        const normalized = normalizeUserCode(candidate);
        let taken;
        try {
          taken = !(await store.setIfAbsent(
            keys.userCode(normalized),
            JSON.stringify({ deviceHash }),
            RECORD_TTL_SECONDS
          ));
        } catch {
          throw new SiloTokenStoreError('claim_failed');
        }
        if (!taken) userCode = candidate;
      }
      if (!userCode) throw new SiloTokenStoreError('claim_failed');
      await put(
        keys.request(deviceHash),
        { status: 'pending', deviceName, devicePlatform, clientPurpose, matchCode, expiresAt },
        RECORD_TTL_SECONDS
      );
      return { deviceCode, userCode, matchCode, expiresAt };
    },

    /** What /activate shows for a typed code: `{status, userCode, matchCode, deviceName, devicePlatform}` or null. */
    async lookup(typed) {
      const found = await findByUserCode(typed);
      if (!found) return null;
      const { record } = found;
      return {
        status: statusOf(record),
        userCode: found.userCode,
        matchCode: record.matchCode,
        deviceName: record.deviceName,
        devicePlatform: record.devicePlatform,
      };
    },

    /**
     * Approves a pending request for the signed-in browser user. `createCredential()` runs only after this
     * browser won the request and resolves to `{account, credential}` (Core's new app password for the device);
     * if it throws, the request is released for another try and the error propagates. Resolves to
     * `{status}`: approved, or the request's state when it was not pending (null when unknown).
     */
    async approve(typed, createCredential) {
      const found = await findByUserCode(typed);
      if (!found) return null;
      const { deviceHash, record } = found;
      if (statusOf(record) !== 'pending') return { status: statusOf(record) };
      if (!(await claim(keys.decided(deviceHash), ttlLeft(record)))) {
        const latest = await read(keys.request(deviceHash));
        return { status: latest ? statusOf(latest) : 'expired' };
      }
      let made;
      try {
        made = await createCredential({
          deviceName: record.deviceName,
          devicePlatform: record.devicePlatform,
        });
      } catch (error) {
        await release(keys.decided(deviceHash));
        throw error;
      }
      await put(
        keys.request(deviceHash),
        {
          ...record,
          status: 'approved',
          approvalSealed: sealSecret(JSON.stringify(made), tokenKey),
        },
        ttlLeft(record)
      );
      return { status: 'approved' };
    },

    /** Denies a pending request. `{status}` as approve, or null when unknown. */
    async deny(typed) {
      const found = await findByUserCode(typed);
      if (!found) return null;
      const { deviceHash, record } = found;
      if (statusOf(record) !== 'pending') return { status: statusOf(record) };
      if (!(await claim(keys.decided(deviceHash), ttlLeft(record)))) {
        const latest = await read(keys.request(deviceHash));
        return { status: latest ? statusOf(latest) : 'expired' };
      }
      await put(keys.request(deviceHash), { ...record, status: 'denied' }, ttlLeft(record));
      return { status: 'denied' };
    },

    /**
     * The device's poll: `{status}` (pending, denied, expired, consumed), `{status: 'approved', account,
     * credential}` exactly once, or null when the device code is unknown.
     */
    async poll(deviceCode) {
      if (typeof deviceCode !== 'string' || !DEVICE_CODE.test(deviceCode)) return null;
      const deviceHash = sha256b64url(deviceCode);
      const record = await read(keys.request(deviceHash));
      if (!record) return null;
      const status = statusOf(record);
      if (status !== 'approved') return { status };
      if (!(await claim(keys.consumed(deviceHash), ttlLeft(record)))) return { status: 'consumed' };
      let approval;
      try {
        approval = JSON.parse(openSecret(record.approvalSealed, tokenKey));
      } catch {
        approval = null;
      }
      // The app password is handed out once: the record keeps only its state.
      const { approvalSealed: _dropped, ...rest } = record;
      void _dropped;
      await put(keys.request(deviceHash), { ...rest, status: 'consumed' }, ttlLeft(record));
      if (!approval?.account || !approval?.credential) return { status: 'expired' };
      return { status: 'approved', account: approval.account, credential: approval.credential };
    },
  };
}
