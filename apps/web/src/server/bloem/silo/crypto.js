import crypto from 'node:crypto';

// Bloem: crypto primitives for the Silo admin façade (opaque tokens, PKCE, the sealed Authentik
// refresh token and signed poster URLs). Pure functions; no secret ever reaches a log or an error
// message from here.

const IV_BYTES = 12;
const TAG_BYTES = 16;
const KEY_BYTES = 32;

/** Decodes a base64 (or base64url) key and insists on 32 bytes, so a misconfigured env fails loudly. */
function decodeKey(keyB64, name = 'key') {
  // Strict alphabet: Buffer.from(…, 'base64') silently skips stray characters.
  const wellFormed = typeof keyB64 === 'string' && /^[A-Za-z0-9+/_-]{42,43}={0,2}$/.test(keyB64);
  const key = wellFormed ? Buffer.from(keyB64, 'base64') : Buffer.alloc(0);
  if (key.length !== KEY_BYTES) {
    throw new Error(`Bloem Silo ${name} must be ${KEY_BYTES} bytes of base64`);
  }
  return key;
}

/** Validates a key without returning it; throws like the functions that use it. */
export function assertKey(keyB64, name) {
  decodeKey(keyB64, name);
}

/** 32 random bytes, base64url (43 characters). */
export function randomToken() {
  return crypto.randomBytes(32).toString('base64url');
}

export function sha256b64url(s) {
  return crypto.createHash('sha256').update(String(s), 'utf8').digest('base64url');
}

/** RFC 7636 S256 code challenge for a code verifier. */
export function pkceS256(verifier) {
  return crypto.createHash('sha256').update(String(verifier), 'ascii').digest('base64url');
}

/** Constant-time string equality (false on any length difference). */
export function safeEqual(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  const left = Buffer.from(a, 'utf8');
  const right = Buffer.from(b, 'utf8');
  return left.length === right.length && crypto.timingSafeEqual(left, right);
}

/** AES-256-GCM: base64url(iv[12] ‖ tag[16] ‖ ciphertext), with a fresh random IV per call. */
export function sealSecret(plain, keyB64) {
  if (typeof plain !== 'string') throw new TypeError('sealSecret needs a string');
  const key = decodeKey(keyB64, 'token key');
  const iv = crypto.randomBytes(IV_BYTES);
  const cipher = crypto.createCipheriv('aes-256-gcm', key, iv);
  const ciphertext = Buffer.concat([cipher.update(plain, 'utf8'), cipher.final()]);
  return Buffer.concat([iv, cipher.getAuthTag(), ciphertext]).toString('base64url');
}

/** Opens sealSecret's output; throws when the key is wrong or the value was tampered with. */
export function openSecret(sealed, keyB64) {
  const key = decodeKey(keyB64, 'token key');
  const bytes = typeof sealed === 'string' ? Buffer.from(sealed, 'base64url') : Buffer.alloc(0);
  if (bytes.length < IV_BYTES + TAG_BYTES) throw new Error('Sealed secret is malformed');
  const decipher = crypto.createDecipheriv('aes-256-gcm', key, bytes.subarray(0, IV_BYTES));
  decipher.setAuthTag(bytes.subarray(IV_BYTES, IV_BYTES + TAG_BYTES));
  return Buffer.concat([
    decipher.update(bytes.subarray(IV_BYTES + TAG_BYTES)),
    decipher.final(),
  ]).toString('utf8');
}

const hmac = (key, payload) => crypto.createHmac('sha256', key).update(payload).digest('base64url');

const isPosterId = (value) => typeof value === 'string' && value !== '' && !value.includes('|');

/**
 * Signs a poster reference: `<payload>.<sig>`, payload = base64url(`sceneId|libraryId|exp`),
 * sig = base64url(HMAC-SHA256(key, payload)). `exp` is in Unix seconds.
 */
export function signPoster({ sceneId, libraryId, exp } = {}, keyB64) {
  if (!isPosterId(sceneId) || !isPosterId(libraryId) || !Number.isSafeInteger(exp) || exp < 0) {
    throw new TypeError('signPoster needs sceneId, libraryId (no "|") and an integer exp');
  }
  const key = decodeKey(keyB64, 'poster key');
  const payload = Buffer.from(`${sceneId}|${libraryId}|${exp}`, 'utf8').toString('base64url');
  return `${payload}.${hmac(key, payload)}`;
}

/** `{sceneId, libraryId}` for a genuine, unexpired poster token; null otherwise. */
export function verifyPoster(token, keyB64, nowSeconds) {
  const key = decodeKey(keyB64, 'poster key');
  if (typeof token !== 'string') return null;
  const parts = token.split('.');
  if (parts.length !== 2 || !parts[0] || !parts[1]) return null;
  const [payload, sig] = parts;
  if (!safeEqual(sig, hmac(key, payload))) return null;

  const fields = Buffer.from(payload, 'base64url').toString('utf8').split('|');
  if (fields.length !== 3) return null;
  const [sceneId, libraryId, expRaw] = fields;
  if (!sceneId || !libraryId || !/^\d{1,15}$/.test(expRaw)) return null;
  if (!(Number(nowSeconds) < Number(expRaw))) return null;
  return { sceneId, libraryId };
}

// Bloem: signed artwork references for the Silo client apps' cards (posters.js createImageUrl): a scene's cover or
// backdrop, a performer's portrait, a studio's logo or mark. Same key and HMAC as the poster links, but five fields
// with a fixed kind marker, so a poster token is never an image token or the reverse.
const IMAGE_TARGETS = Object.freeze({
  scene: Object.freeze(['cover', 'backdrop']),
  performer: Object.freeze(['portrait']),
  studio: Object.freeze(['logo', 'mark']),
});
const IMAGE_MARK = 'i1';

/**
 * Signs an artwork reference: `<payload>.<sig>`, payload = base64url(`i1|kind|targetId|libraryId|role|exp`).
 * `kind`/`role`: scene cover|backdrop, performer portrait, studio logo|mark. `exp` in Unix seconds.
 */
export function signImage({ kind, targetId, libraryId, role, exp } = {}, keyB64) {
  if (
    !Object.hasOwn(IMAGE_TARGETS, kind) ||
    !IMAGE_TARGETS[kind].includes(role) ||
    !isPosterId(targetId) ||
    !isPosterId(libraryId) ||
    !Number.isSafeInteger(exp) ||
    exp < 0
  ) {
    throw new TypeError(
      'signImage needs a known kind and role, targetId, libraryId (no "|") and an integer exp'
    );
  }
  const key = decodeKey(keyB64, 'poster key');
  const payload = Buffer.from(
    `${IMAGE_MARK}|${kind}|${targetId}|${libraryId}|${role}|${exp}`,
    'utf8'
  ).toString('base64url');
  return `${payload}.${hmac(key, payload)}`;
}

/** `{kind, targetId, libraryId, role}` for a genuine, unexpired image token; null otherwise. */
export function verifyImage(token, keyB64, nowSeconds) {
  const key = decodeKey(keyB64, 'poster key');
  if (typeof token !== 'string') return null;
  const parts = token.split('.');
  if (parts.length !== 2 || !parts[0] || !parts[1]) return null;
  const [payload, sig] = parts;
  if (!safeEqual(sig, hmac(key, payload))) return null;

  const fields = Buffer.from(payload, 'base64url').toString('utf8').split('|');
  if (fields.length !== 6 || fields[0] !== IMAGE_MARK) return null;
  const [, kind, targetId, libraryId, role, expRaw] = fields;
  if (!Object.hasOwn(IMAGE_TARGETS, kind) || !IMAGE_TARGETS[kind].includes(role)) return null;
  if (!targetId || !libraryId || !/^\d{1,15}$/.test(expRaw)) return null;
  if (!(Number(nowSeconds) < Number(expRaw))) return null;
  return { kind, targetId, libraryId, role };
}
