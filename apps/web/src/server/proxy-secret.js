import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

// The authenticated reverse-proxy hop. The reverse proxy sets one request header to
// a shared value that only it and Web know, overwriting whatever a client sent under that name.
// Web believes forwarded client-address headers only on a request that carries the value
// (client-address.js); any other request is still served, keyed on its direct peer.
//
// Settings (proxySecretFromEnv):
// - VELVET_WEB_PROXY_SECRET_FILE: absolute path to a file holding the value (a mounted container
//   secret). Preferred: the value never enters the process environment.
// - VELVET_WEB_PROXY_SECRET: the value itself, for setups without secret files, like Web's other
//   keys. Removed from process.env once read. Setting both fails startup.
// - VELVET_WEB_PROXY_SECRET_HEADER: the header name, X-Velvet-Proxy-Secret by default.
//
// The value is never logged and never leaves Web: the header is removed from every request
// (headers and rawHeaders) before anything else reads it, and withoutForwardedHeaders drops it
// from any header bag a proxy copies on. Only its SHA-256 digest is kept, in a closure.
//
// Startup messages avoid the word "secret" directly before a space, colon or equals sign: the
// structured logger redacts what follows such a word (logger.js), which would blank the message.

export const DEFAULT_PROXY_SECRET_HEADER = 'x-velvet-proxy-secret';
export const MIN_PROXY_SECRET_LENGTH = 32;
// A value of 32 or more characters drawn from fewer than 8 distinct ones is a placeholder or a
// repeated pattern, not a random key. `openssl rand -hex 32` gives about 16.
const MIN_DISTINCT_CHARACTERS = 8;
const MAX_FILE_BYTES = 4 << 10;
// Header-safe and free of commas and spaces: Node joins a repeated header as "a, b", so a joined
// value can never equal the configured one. Hex, base64 and base64url keys all fit.
const VALUE_CHARACTERS = /^[A-Za-z0-9._~+/=-]+$/;
const HEADER_NAME = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
// Names the proxy or Web already give a meaning: hop-by-hop and framing headers, credentials,
// browser-set headers, and Velvet's own protocol namespace. The forwarded headers themselves are
// named only in client-address.js (trust-policy-guard.node.test.js), which passes its own check
// as `reservedHeader`.
const RESERVED_HEADER =
  /^(?:x-real-ip|host|cookie|authorization|proxy-.*|connection|upgrade|keep-alive|te|trailer|transfer-encoding|content-.*|origin|referer|sec-.*|velvet-.*)$/;

const VALUE_ENV = 'VELVET_WEB_PROXY_SECRET';
const FILE_ENV = 'VELVET_WEB_PROXY_SECRET_FILE';
const HEADER_ENV = 'VELVET_WEB_PROXY_SECRET_HEADER';
const GENERATE = 'Generate one with `openssl rand -hex 32`.';

// Every name a proxy hop value has travelled under in this process: withoutForwardedHeaders drops
// them from copied header bags even when no value is configured.
const hopHeaderNames = new Set([DEFAULT_PROXY_SECRET_HEADER]);

/** Whether a header name carries the proxy hop value (case-insensitive). */
export const isProxySecretHeader = (name) => hopHeaderNames.has(String(name).toLowerCase());

const digest = (value) => crypto.createHash('sha256').update(value, 'utf8').digest();

/**
 * Removes one header from a request, in every form Node keeps it: req.headers, the rawHeaders
 * name/value list and req.headersDistinct. Returns the value Node joined in req.headers and how
 * many times the name appeared.
 */
export const takeRequestHeader = (request, name) => {
  const headers = request?.headers;
  const joined = headers && typeof headers === 'object' ? headers[name] : undefined;
  if (headers && typeof headers === 'object') delete headers[name];
  const raw = request?.rawHeaders;
  let count = 0;
  if (Array.isArray(raw)) {
    for (let index = raw.length - 2; index >= 0; index -= 2) {
      if (String(raw[index]).toLowerCase() === name) {
        raw.splice(index, 2);
        count += 1;
      }
    }
    // Node builds headersDistinct lazily from its own count of raw header pairs, not from
    // rawHeaders.length, so after a splice the lazy build would read past the end (and an earlier
    // read would keep the value cached). Set it from what is left instead.
    if (count > 0) {
      const distinct = Object.create(null);
      for (let index = 0; index + 1 < raw.length; index += 2) {
        const key = String(raw[index]).toLowerCase();
        (distinct[key] ??= []).push(String(raw[index + 1]));
      }
      request.headersDistinct = distinct;
    }
  }
  // A request object without rawHeaders (one built by hand) still counts its own value.
  if (count === 0 && joined !== undefined) count = Array.isArray(joined) ? joined.length : 1;
  return { value: joined, count };
};

const parseHeaderName = (value, reservedHeader = () => false) => {
  const text = String(value ?? '').trim();
  if (text === '') return DEFAULT_PROXY_SECRET_HEADER;
  const name = text.toLowerCase();
  if (!HEADER_NAME.test(name) || RESERVED_HEADER.test(name) || reservedHeader(name)) {
    throw new Error(
      `${HEADER_ENV} must be a plain header name of letters, digits and hyphens that the proxy ` +
        'and Web do not already use (no client-address, Host, Cookie, Authorization, Content-*, ' +
        'Sec-*, Velvet-* or hop-by-hop header). Leave it unset for X-Velvet-Proxy-Secret.'
    );
  }
  return name;
};

// The problem with a configured value, worded without repeating it, or null when it is usable.
const valueProblem = (value) => {
  if (value.length < MIN_PROXY_SECRET_LENGTH) {
    return `it must be at least ${MIN_PROXY_SECRET_LENGTH} characters`;
  }
  if (!VALUE_CHARACTERS.test(value)) {
    return 'it may hold only letters, digits and . _ ~ + / = - (no spaces or commas)';
  }
  if (new Set(value).size < MIN_DISTINCT_CHARACTERS) {
    return 'it uses too few distinct characters to be a random key';
  }
  return null;
};

const readValueFile = (file, readFile) => {
  if (!path.isAbsolute(file)) throw new Error(`${FILE_ENV} must be an absolute path.`);
  let contents;
  try {
    contents = readFile(file);
  } catch {
    // Never the error itself: it names the path only, but keep the line one fixed sentence.
    throw new Error(`${FILE_ENV} names a file Web cannot read.`);
  }
  const bytes = Buffer.isBuffer(contents) ? contents : Buffer.from(String(contents), 'utf8');
  if (bytes.length > MAX_FILE_BYTES) throw new Error(`${FILE_ENV} must not exceed 4 KiB.`);
  return bytes.toString('utf8').trim();
};

/**
 * A proxy hop check for one header and value: `verified(request)` takes the header off the
 * request (takeRequestHeader) and answers, once per request, whether it carried exactly one copy
 * of the value. The answer is remembered for that request, so every later reader (req.ip, the
 * rate limits, a WebSocket upgrade) gets the same one after the header is gone. The digests are
 * compared in constant time, so the value doesn't leak through timing; hashing a candidate still
 * takes time in proportion to the candidate's own length.
 */
export const createProxyHop = ({
  header = DEFAULT_PROXY_SECRET_HEADER,
  value,
  reservedHeader = () => false,
}) => {
  const name = parseHeaderName(header, reservedHeader);
  const problem = valueProblem(String(value ?? ''));
  if (problem) throw new Error(`The reverse proxy hop value is unusable: ${problem}. ${GENERATE}`);
  hopHeaderNames.add(name);
  const expected = digest(String(value));
  const verdicts = new WeakMap();
  const verified = (request) => {
    if (!request || typeof request !== 'object') return false;
    if (verdicts.has(request)) return verdicts.get(request);
    const { value: sent, count } = takeRequestHeader(request, name);
    const ok =
      count === 1 &&
      typeof sent === 'string' &&
      sent !== '' &&
      crypto.timingSafeEqual(digest(sent), expected);
    verdicts.set(request, ok);
    return ok;
  };
  return Object.freeze({ header: name, verified });
};

/**
 * The proxy hop from the environment, or null when no value is configured. Throws, with a message
 * that never repeats the value, on: both the value and the file set; a relative, unreadable,
 * oversized or empty file; a value that is too short, uses other characters or is not random; a
 * reserved or malformed header name; or a header name without a value. Removes
 * VELVET_WEB_PROXY_SECRET from `env` once read, so no child process inherits it.
 * `reservedHeader(name)` rejects further header names (client-address.js: the forwarded ones).
 */
export const proxySecretFromEnv = (
  env = process.env,
  { readFile = fs.readFileSync, reservedHeader = () => false } = {}
) => {
  const rawDirect = String(env[VALUE_ENV] ?? '');
  const direct = rawDirect.trim();
  delete env[VALUE_ENV];
  const rawFile = String(env[FILE_ENV] ?? '');
  const file = rawFile.trim();
  const headerSetting = String(env[HEADER_ENV] ?? '').trim();
  // An empty variable means off; one holding only whitespace is a mistake, not a choice, and
  // starting in the address-only trust mode would hide it.
  if (rawDirect !== '' && direct === '') throw new Error(`${VALUE_ENV} holds only whitespace.`);
  if (rawFile !== '' && file === '') throw new Error(`${FILE_ENV} holds only whitespace.`);
  if (direct && file) throw new Error(`Set only one of ${FILE_ENV} and ${VALUE_ENV}.`);
  const value = file ? readValueFile(file, readFile) : direct;
  if (file && value === '') throw new Error(`${FILE_ENV} names an empty file.`);
  if (!value) {
    if (headerSetting) {
      throw new Error(
        `${HEADER_ENV} is set without the value the proxy sends: set ${FILE_ENV} ` +
          `(or ${VALUE_ENV}), or remove the header name.`
      );
    }
    return null;
  }
  const name = parseHeaderName(headerSetting, reservedHeader);
  const problem = valueProblem(value);
  if (problem) {
    throw new Error(
      `Refusing to start: the reverse proxy hop value (${file ? FILE_ENV : VALUE_ENV}) is ` +
        `unusable, ${problem}. ${GENERATE}`
    );
  }
  return createProxyHop({ header: name, value, reservedHeader });
};

/** A header name as operators write it, for startup lines: x-velvet-proxy-secret -> X-Velvet-Proxy-Secret. */
export const displayHeaderName = (name) =>
  name.replace(/(^|-)([a-z])/g, (_match, dash, letter) => dash + letter.toUpperCase());
