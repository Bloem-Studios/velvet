// Go's `http.ServeContent` (net/http/fs.go in the Go release apps/server/go.mod builds with,
// 1.27) and the parts of Go's HTTP server that shape its answers, ported for the golden fake Core
// (test-only). Core serves every media answer through ServeContent, so the fake Core must answer
// as it does: the preconditions (If-Match, If-Unmodified-Since, If-None-Match, If-Modified-Since,
// If-Range), Range parsing and its fallbacks, multipart/byteranges, and the header deletions in
// `serveError` and `writeNotModified`. Each step names the Go function it follows; any
// difference from Go is a bug here.

import crypto from 'node:crypto';

// textproto.TrimString: ASCII space, tab, CR and LF.
const trimString = (value) => value.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, '');

// strconv.ParseInt(s, 10, 64) as parseRange uses it: an optional sign, decimal digits, int64.
const INT64_MAX = 2n ** 63n - 1n;
const INT64_MIN = -(2n ** 63n);
const parseInt64 = (text) => {
  if (!/^[+-]?\d+$/.test(text)) return null;
  const value = BigInt(text);
  return value > INT64_MAX || value < INT64_MIN ? null : value;
};

// http.ParseTime: TimeFormat (IMF-fixdate), RFC 850 and ANSI C asctime, in seconds since the
// epoch, or null.
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const IMF_FIXDATE =
  /^(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun), (\d{2}) ([A-Z][a-z]{2}) (\d{4}) (\d{2}):(\d{2}):(\d{2}) GMT$/;
const RFC850 =
  /^(?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday), (\d{2})-([A-Z][a-z]{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2}) GMT$/;
const ASCTIME =
  /^(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun) ([A-Z][a-z]{2}) ([ \d]\d) (\d{2}):(\d{2}):(\d{2}) (\d{4})$/;
const utcSeconds = (year, month, day, hours, minutes, seconds) => {
  const monthIndex = MONTHS.indexOf(month);
  if (monthIndex < 0) return null;
  const date = new Date(Date.UTC(year, monthIndex, day, hours, minutes, seconds));
  // Go's time.Parse refuses out-of-range fields (31 Feb, 25:00).
  if (
    date.getUTCMonth() !== monthIndex ||
    date.getUTCDate() !== day ||
    date.getUTCHours() !== hours ||
    date.getUTCMinutes() !== minutes ||
    date.getUTCSeconds() !== seconds
  ) {
    return null;
  }
  return date.getTime() / 1000;
};
export const parseHttpTime = (text) => {
  const value = String(text);
  const fixdate = value.match(IMF_FIXDATE);
  if (fixdate) {
    const [, day, month, year, hours, minutes, seconds] = fixdate;
    return utcSeconds(+year, month, +day, +hours, +minutes, +seconds);
  }
  const rfc850 = value.match(RFC850);
  if (rfc850) {
    const [, day, month, year, hours, minutes, seconds] = rfc850;
    // Go reads a two-digit year 69-99 as 19xx and 00-68 as 20xx.
    const fullYear = +year + (+year >= 69 ? 1900 : 2000);
    return utcSeconds(fullYear, month, +day, +hours, +minutes, +seconds);
  }
  const asctime = value.match(ASCTIME);
  if (asctime) {
    const [, month, day, hours, minutes, seconds, year] = asctime;
    return utcSeconds(+year, month, +day.trim(), +hours, +minutes, +seconds);
  }
  return null;
};

// scanETag: a syntactically valid ETag at the start of `text`, and the text after it.
const scanETag = (text) => {
  const value = trimString(text);
  const start = value.startsWith('W/') ? 2 : 0;
  if (value.length - start < 2 || value[start] !== '"') return ['', ''];
  for (let index = start + 1; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    if (code === 0x22) return [value.slice(0, index + 1), value.slice(index + 1)];
    if (!(code === 0x21 || (code >= 0x23 && code <= 0x7e) || code >= 0x80)) return ['', ''];
  }
  return ['', ''];
};
const etagStrongMatch = (left, right) => left === right && left !== '' && left[0] === '"';
const etagWeakMatch = (left, right) => left.replace(/^W\//, '') === right.replace(/^W\//, '');

// condResult
const NONE = 'none';
const TRUE = 'true';
const FALSE = 'false';

// The list walk shared by checkIfMatch and checkIfNoneMatch: true when '*' or an ETag matches,
// false when the list ends or an entry does not parse.
const listMatches = (header, matches) => {
  let rest = header;
  for (;;) {
    rest = trimString(rest);
    if (rest.length === 0) return false;
    if (rest[0] === ',') {
      rest = rest.slice(1);
      continue;
    }
    if (rest[0] === '*') return true;
    const [etag, remain] = scanETag(rest);
    if (etag === '') return false;
    if (matches(etag)) return true;
    rest = remain;
  }
};

const checkIfMatch = (request, etag) => {
  const header = request.header('if-match');
  if (!header) return NONE;
  return listMatches(header, (candidate) => etagStrongMatch(candidate, etag)) ? TRUE : FALSE;
};

// isZeroTime: the zero time or the Unix epoch.
const isZeroTime = (seconds) => seconds === null || seconds === 0;

const checkIfUnmodifiedSince = (request, modtime) => {
  const header = request.header('if-unmodified-since');
  if (!header || isZeroTime(modtime)) return NONE;
  const since = parseHttpTime(header);
  if (since === null) return NONE;
  return modtime <= since ? TRUE : FALSE;
};

const checkIfNoneMatch = (request, etag) => {
  const header = request.header('if-none-match');
  if (!header) return NONE;
  return listMatches(header, (candidate) => etagWeakMatch(candidate, etag)) ? FALSE : TRUE;
};

const checkIfModifiedSince = (request, modtime) => {
  if (request.method !== 'GET' && request.method !== 'HEAD') return NONE;
  const header = request.header('if-modified-since');
  if (!header || isZeroTime(modtime)) return NONE;
  const since = parseHttpTime(header);
  if (since === null) return NONE;
  return modtime <= since ? FALSE : TRUE;
};

const checkIfRange = (request, etag, modtime) => {
  if (request.method !== 'GET' && request.method !== 'HEAD') return NONE;
  const header = request.header('if-range');
  if (!header) return NONE;
  const [candidate] = scanETag(header);
  if (candidate !== '') return etagStrongMatch(candidate, etag) ? TRUE : FALSE;
  if (modtime === null) return FALSE;
  const at = parseHttpTime(header);
  return at !== null && at === modtime ? TRUE : FALSE;
};

export const INVALID_RANGE = 'invalid range';
export const NO_OVERLAP = 'invalid range: failed to overlap';
const MAX_CONTENT_RANGES = 200;

/**
 * parseRange: `[{ start, length }]`, `[]` when there is no header (or more than 200 specs), or
 * `{ error }` with Go's message.
 */
export const parseRange = (header, size) => {
  if (!header) return [];
  const prefix = 'bytes=';
  if (!header.startsWith(prefix)) return { error: INVALID_RANGE };
  const specs = header.slice(prefix.length).split(',');
  if (specs.length > MAX_CONTENT_RANGES) return [];
  const total = BigInt(size);
  const ranges = [];
  let noOverlap = false;
  for (const raw of specs) {
    const spec = trimString(raw);
    if (spec === '') continue;
    const dash = spec.indexOf('-');
    if (dash < 0) return { error: INVALID_RANGE };
    const start = trimString(spec.slice(0, dash));
    const end = trimString(spec.slice(dash + 1));
    if (start === '') {
      // <suffix-length>: the last `end` bytes.
      if (end === '' || end[0] === '-') return { error: INVALID_RANGE };
      let suffix = parseInt64(end);
      if (suffix === null || suffix < 0n) return { error: INVALID_RANGE };
      if (suffix > total) suffix = total;
      ranges.push({ start: Number(total - suffix), length: Number(suffix) });
      continue;
    }
    const first = parseInt64(start);
    if (first === null || first < 0n) return { error: INVALID_RANGE };
    if (first >= total) {
      noOverlap = true;
      continue;
    }
    if (end === '') {
      ranges.push({ start: Number(first), length: Number(total - first) });
      continue;
    }
    let last = parseInt64(end);
    if (last === null || first > last) return { error: INVALID_RANGE };
    if (last >= total) last = total - 1n;
    ranges.push({ start: Number(first), length: Number(last - first + 1n) });
  }
  if (noOverlap && ranges.length === 0) return { error: NO_OVERLAP };
  return ranges;
};

const contentRange = ({ start, length }, size) => `bytes ${start}-${start + length - 1}/${size}`;

// The multipart body serveContent streams: mime/multipart.Writer with a random 30-byte hex
// boundary, part headers in sorted order, CRLF line ends.
const multipartBody = (ranges, contentType, size, content) => {
  const boundary = crypto.randomBytes(30).toString('hex');
  const chunks = ranges.flatMap((range, index) => [
    Buffer.from(
      `${index === 0 ? '' : '\r\n'}--${boundary}\r\n` +
        `Content-Range: ${contentRange(range, size)}\r\n` +
        `Content-Type: ${contentType}\r\n\r\n`
    ),
    Buffer.from(content.subarray(range.start, range.start + range.length)),
  ]);
  chunks.push(Buffer.from(`\r\n--${boundary}--\r\n`));
  return { boundary, body: Buffer.concat(chunks) };
};

/** A response header map with Go's case-insensitive names, for the headers a handler sets. */
export const goHeaders = (entries = {}) => {
  const map = new Map(Object.entries(entries).map(([name, value]) => [name.toLowerCase(), value]));
  return {
    get: (name) => map.get(name.toLowerCase()),
    has: (name) => map.has(name.toLowerCase()),
    set: (name, value) => map.set(name.toLowerCase(), value),
    delete: (name) => map.delete(name.toLowerCase()),
    entries: () => Object.fromEntries(map),
  };
};

/**
 * What Go's server sends when a handler writes `status` and `body` with `headers`: a 304 drops
 * Content-Type, Content-Length and Transfer-Encoding (suppressedHeaders304); otherwise a finished
 * handler's small body gets its Content-Length, on HEAD too; HEAD and 304 send no body.
 */
export const goServerAnswer = (method, status, headers, body = new Uint8Array(0)) => {
  if (status === 304) {
    for (const name of ['content-type', 'content-length', 'transfer-encoding']) {
      headers.delete(name);
    }
  } else if (!headers.has('content-length')) {
    headers.set('content-length', String(body.length));
  }
  return {
    status,
    headers: headers.entries(),
    body: method === 'HEAD' || status === 304 ? null : body,
  };
};

// http.Error: deletes Content-Length, sets a plain-text type and nosniff, writes `text\n`.
const httpError = (method, headers, text, status) => {
  headers.delete('content-length');
  headers.set('content-type', 'text/plain; charset=utf-8');
  headers.set('x-content-type-options', 'nosniff');
  return goServerAnswer(method, status, headers, Buffer.from(`${text}\n`));
};

// serveError: a caller's success-only headers are not meant for an error.
const serveError = (method, headers, text, status) => {
  for (const name of ['cache-control', 'content-encoding', 'etag', 'last-modified']) {
    headers.delete(name);
  }
  return httpError(method, headers, text, status);
};

// writeNotModified (RFC 7232 section 4.1).
const writeNotModified = (method, headers) => {
  for (const name of ['content-type', 'content-length', 'content-encoding']) headers.delete(name);
  if (headers.get('etag')) headers.delete('last-modified');
  return goServerAnswer(method, 304, headers);
};

/**
 * http.ServeContent for a handler that already set `headers` (a `goHeaders` map). `request` is
 * `{ method, header(name) }`; `modtime` is the content's modification time as an HTTP date.
 * Every Core media handler sets Content-Type first, so the type is never sniffed here.
 * Returns `{ status, headers, body }`.
 */
export function serveContent(request, headers, modtime, content) {
  const { method } = request;
  const modSeconds = modtime ? parseHttpTime(modtime) : null;
  // setLastModified
  if (!isZeroTime(modSeconds)) headers.set('last-modified', modtime);

  // checkPreconditions (RFC 7232 section 6)
  const etag = headers.get('etag') ?? '';
  let condition = checkIfMatch(request, etag);
  if (condition === NONE) condition = checkIfUnmodifiedSince(request, modSeconds);
  if (condition === FALSE) return goServerAnswer(method, 412, headers);
  const noneMatch = checkIfNoneMatch(request, etag);
  if (noneMatch === FALSE) {
    return method === 'GET' || method === 'HEAD'
      ? writeNotModified(method, headers)
      : goServerAnswer(method, 412, headers);
  }
  if (noneMatch === NONE && checkIfModifiedSince(request, modSeconds) === FALSE) {
    return writeNotModified(method, headers);
  }
  let rangeHeader = request.header('range') ?? '';
  if (rangeHeader && checkIfRange(request, etag, modSeconds) === FALSE) rangeHeader = '';

  const contentType = headers.get('content-type');
  if (contentType === undefined) throw new Error('Core media handlers always set Content-Type');
  const size = content.length;
  let ranges = parseRange(rangeHeader, size);
  if (ranges.error === NO_OVERLAP && size === 0) {
    // An empty file ignores the range and answers 200.
    ranges = [];
  } else if (ranges.error) {
    if (ranges.error === NO_OVERLAP) headers.set('content-range', `bytes */${size}`);
    return serveError(method, headers, ranges.error, 416);
  }
  // More bytes than the content holds: probably an attack or a dumb client; ignore the range.
  if (ranges.reduce((sum, range) => sum + range.length, 0) > size) ranges = [];

  let status = 200;
  let body = content;
  if (ranges.length === 1) {
    const [range] = ranges;
    status = 206;
    body = content.subarray(range.start, range.start + range.length);
    headers.set('content-range', contentRange(range, size));
  } else if (ranges.length > 1) {
    status = 206;
    const multipart = multipartBody(ranges, contentType, size, content);
    body = multipart.body;
    headers.set('content-type', `multipart/byteranges; boundary=${multipart.boundary}`);
  }
  headers.set('accept-ranges', 'bytes');
  if (ranges.length > 0 || !headers.get('content-encoding')) {
    headers.set('content-length', String(body.length));
  }
  return goServerAnswer(method, status, headers, body);
}

/** Core's etagMatches (httpapi/images.go), which Core runs itself before ServeContent. */
export const coreEtagMatches = (header, etag) =>
  String(header || '')
    .split(',')
    .map((candidate) => candidate.trim())
    .some(
      (candidate) =>
        candidate === '*' || candidate === etag || candidate.replace(/^W\//, '') === etag
    );
