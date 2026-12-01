import crypto from 'node:crypto';

import { openSecret, safeEqual, sealSecret } from './crypto.js';

// Bloem: the Silo playback sessions of the façade (playback.js), in Valkey. A session is one playback attempt of a
// Silo app: its owner (Velvet account digest), the app password sealed with BLOEM_SILO_TOKEN_KEY (so a media
// request carrying only the signed `st` can still reach Core as the owner), the scene and rendition, the Core
// playback session that makes Velvet's Now Playing show it, the last sequenced progress sample, and, once stopped,
// the stop receipt. Records outlive the play by RECORD_TTL_SECONDS so a late stop replays and a late media
// request gets 410; a session is live for LIVE_MS after its start or latest progress.
//
// Never logged: the sealed credential, stream tokens.

export const RECORD_TTL_SECONDS = 24 * 3600;
export const LIVE_MS = 6 * 3600 * 1000;

export class PlaybackStoreError extends Error {
  constructor(operation) {
    super(`Silo playback store ${operation} failed`);
    this.name = 'PlaybackStoreError';
  }
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

/** A canonical lowercase session id (Silo's apps refuse anything else). */
export const isSessionId = (value) => typeof value === 'string' && UUID.test(value);

const digest = (value) => crypto.createHash('sha256').update(String(value)).digest('hex');

export function createPlaybackSessions({
  store,
  tokenKey,
  now = Date.now,
  prefix = 'bloem:silo:playback:',
}) {
  if (typeof tokenKey !== 'string' || !tokenKey)
    throw new TypeError('playback sessions need the token key');
  const streamKey = crypto
    .createHash('sha256')
    .update('bloem-silo-stream-v1\0')
    .update(tokenKey)
    .digest();
  const sessionKey = (sid) => `${prefix}session:${sid}`;
  // Attempt ids are the client's; the key holds a digest of owner and attempt, never the raw values.
  const attemptKey = (owner, attemptId) => `${prefix}attempt:${digest(`${owner}\0${attemptId}`)}`;
  const locks = new Map();

  const read = async (key) => {
    try {
      return typeof store.getStrict === 'function'
        ? await store.getStrict(key)
        : await store.get(key);
    } catch {
      throw new PlaybackStoreError('read');
    }
  };

  async function get(sid) {
    if (!isSessionId(sid)) return null;
    const record = await read(sessionKey(sid));
    return record && typeof record === 'object' && record.id === sid ? record : null;
  }

  async function save(record) {
    let saved;
    try {
      saved = await store.set(sessionKey(record.id), record, RECORD_TTL_SECONDS);
    } catch {
      saved = false;
    }
    if (saved === false) throw new PlaybackStoreError('write');
    return record;
  }

  /** Claims an attempt id for an owner; true when this call claimed it. `value` is a JSON-able object. */
  async function claimAttempt(owner, attemptId, value) {
    try {
      return await store.setIfAbsent(
        attemptKey(owner, attemptId),
        JSON.stringify(value),
        RECORD_TTL_SECONDS
      );
    } catch {
      throw new PlaybackStoreError('claim');
    }
  }

  const readAttempt = (owner, attemptId) => read(attemptKey(owner, attemptId));

  /** Drops a claim this call made (a start that failed), so the client can retry the same attempt. */
  async function releaseAttempt(owner, attemptId, value) {
    try {
      if (typeof store.deleteIfEquals === 'function') {
        await store.deleteIfEquals(attemptKey(owner, attemptId), JSON.stringify(value));
      } else {
        await store.del(attemptKey(owner, attemptId));
      }
    } catch {
      // The claim expires with the record lifetime.
    }
  }

  const sign = (payload) =>
    crypto.createHmac('sha256', streamKey).update(payload).digest('base64url');

  /** The signed stream reference for clients without header-authenticated media: valid for this session only. */
  function streamToken(sid, expiresAtMs) {
    const payload = Buffer.from(`${sid}|${Math.floor(expiresAtMs / 1000)}`, 'utf8').toString(
      'base64url'
    );
    return `${payload}.${sign(payload)}`;
  }

  function verifyStreamToken(token, sid) {
    if (typeof token !== 'string' || token.length > 256) return false;
    const [payload, signature, extra] = token.split('.');
    if (!payload || !signature || extra !== undefined || !safeEqual(signature, sign(payload)))
      return false;
    const [tokenSid, exp] = Buffer.from(payload, 'base64url').toString('utf8').split('|');
    return tokenSid === sid && /^\d{1,12}$/.test(exp ?? '') && now() < Number(exp) * 1000;
  }

  const sealCredential = (credential) =>
    credential && typeof credential === 'object'
      ? sealSecret(JSON.stringify(credential), tokenKey)
      : null;

  function openCredential(sealed) {
    if (typeof sealed !== 'string' || !sealed) return null;
    try {
      const credential = JSON.parse(openSecret(sealed, tokenKey));
      return credential && typeof credential === 'object' ? credential : null;
    } catch {
      return null;
    }
  }

  /** Runs fn with this process's other writers of the same session waiting (progress, stop, replan). */
  function withLock(sid, fn) {
    const previous = locks.get(sid) ?? Promise.resolve();
    const run = previous.then(fn, fn);
    const tail = run.catch(() => {});
    locks.set(sid, tail);
    tail.then(() => {
      if (locks.get(sid) === tail) locks.delete(sid);
    });
    return run;
  }

  return {
    newId: () => crypto.randomUUID().toLowerCase(),
    get,
    save,
    claimAttempt,
    readAttempt,
    releaseAttempt,
    streamToken,
    verifyStreamToken,
    sealCredential,
    openCredential,
    withLock,
  };
}

/** True when the session no longer plays: stopped, or live time ran out. */
export const sessionEnded = (session, nowMs) =>
  Boolean(session.stopped) || nowMs > session.liveUntil;
