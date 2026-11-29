// The expected answers were measured from Go 1.27's http.ServeContent behind httptest.Server, on
// the same 16-byte body and preset headers, the way Core's media handlers call it.
import { describe, expect, it } from 'vitest';

import {
  coreEtagMatches,
  goHeaders,
  goServerAnswer,
  parseHttpTime,
  serveContent,
} from './go-serve-content.js';

const BODY = Uint8Array.from({ length: 16 }, (_, index) => index + 1);
const MODIFIED = 'Fri, 02 Jan 2026 03:04:05 GMT';
// Core's original download (playback.go): no 304 of its own before ServeContent.
const originalHeaders = () =>
  goHeaders({
    'Cache-Control': 'private, no-store',
    'Content-Disposition': 'attachment',
    ETag: '"abc"',
    'Content-Type': 'video/mp4',
  });
const serve = (method, requestHeaders = {}, headers = originalHeaders()) => {
  const lower = Object.fromEntries(
    Object.entries(requestHeaders).map(([name, value]) => [name.toLowerCase(), value])
  );
  const answer = serveContent({ method, header: (name) => lower[name] }, headers, MODIFIED, BODY);
  return { ...answer, body: answer.body === null ? null : Buffer.from(answer.body) };
};
const SUCCESS = {
  'accept-ranges': 'bytes',
  'cache-control': 'private, no-store',
  'content-disposition': 'attachment',
  'content-type': 'video/mp4',
  etag: '"abc"',
  'last-modified': MODIFIED,
};

describe('Go http.ServeContent port', () => {
  it('answers the whole body and a single range', () => {
    expect(serve('GET')).toEqual({
      status: 200,
      headers: { ...SUCCESS, 'content-length': '16' },
      body: Buffer.from(BODY),
    });
    expect(serve('GET', { Range: 'bytes=0-3' })).toEqual({
      status: 206,
      headers: { ...SUCCESS, 'content-length': '4', 'content-range': 'bytes 0-3/16' },
      body: Buffer.from([1, 2, 3, 4]),
    });
    expect(serve('GET', { Range: 'bytes=-4' }).headers['content-range']).toBe('bytes 12-15/16');
    expect(serve('GET', { Range: 'bytes=-100' }).headers['content-range']).toBe('bytes 0-15/16');
    expect(serve('GET', { Range: 'bytes=0-99' }).headers['content-range']).toBe('bytes 0-15/16');
    expect(serve('GET', { Range: 'bytes= 0 - 3 ' }).headers['content-range']).toBe('bytes 0-3/16');
    expect(serve('HEAD', { Range: 'bytes=0-3' })).toMatchObject({ status: 206, body: null });
  });

  it('answers a range past the end as serveError does', () => {
    const errorHeaders = {
      'content-disposition': 'attachment',
      'content-length': '33',
      'content-range': 'bytes */16',
      'content-type': 'text/plain; charset=utf-8',
      'x-content-type-options': 'nosniff',
    };
    expect(serve('GET', { Range: 'bytes=100-' })).toEqual({
      status: 416,
      headers: errorHeaders,
      body: Buffer.from('invalid range: failed to overlap\n'),
    });
    expect(serve('HEAD', { Range: 'bytes=100-' })).toEqual({
      status: 416,
      headers: errorHeaders,
      body: null,
    });
    expect(serve('GET', { Range: 'bytes=100-,200-' }).status).toBe(416);
  });

  it('answers an invalid range with 416 and no Content-Range', () => {
    for (const range of ['bytes=5-3', 'items=0-1', 'bytes=x-1', 'bytes=-', 'bytes=3']) {
      expect(serve('GET', { Range: range }), range).toEqual({
        status: 416,
        headers: {
          'content-disposition': 'attachment',
          'content-length': '14',
          'content-type': 'text/plain; charset=utf-8',
          'x-content-type-options': 'nosniff',
        },
        body: Buffer.from('invalid range\n'),
      });
    }
  });

  it('answers several ranges as multipart/byteranges, and falls back as Go does', () => {
    const answer = serve('GET', { Range: 'bytes=0-1,,4-5' });
    const boundary = answer.headers['content-type'].replace('multipart/byteranges; boundary=', '');
    expect(boundary).toMatch(/^[0-9a-f]{60}$/);
    expect(answer.status).toBe(206);
    expect(answer.headers['content-length']).toBe('314');
    expect(answer.headers['content-range']).toBeUndefined();
    expect(answer.body.toString('latin1')).toBe(
      `--${boundary}\r\nContent-Range: bytes 0-1/16\r\nContent-Type: video/mp4\r\n\r\n\x01\x02\r\n` +
        `--${boundary}\r\nContent-Range: bytes 4-5/16\r\nContent-Type: video/mp4\r\n\r\n\x05\x06\r\n` +
        `--${boundary}--\r\n`
    );
    // More bytes than the body holds: the range is ignored.
    expect(serve('GET', { Range: 'bytes=0-10,5-15' })).toMatchObject({
      status: 200,
      headers: { 'content-length': '16' },
    });
    // A spec past the end is skipped while another overlaps.
    expect(serve('GET', { Range: 'bytes=0-1,100-' }).headers['content-range']).toBe('bytes 0-1/16');
    // More than 200 specs: the header is ignored.
    expect(serve('GET', { Range: `bytes=${Array(201).fill('0-0').join(',')}` }).status).toBe(200);
  });

  it('answers conditional requests', () => {
    const notModified = {
      status: 304,
      headers: {
        'cache-control': 'private, no-store',
        'content-disposition': 'attachment',
        etag: '"abc"',
      },
      body: null,
    };
    expect(serve('GET', { 'If-None-Match': '"abc"' })).toEqual(notModified);
    expect(serve('GET', { 'If-None-Match': 'W/"abc"' })).toEqual(notModified);
    expect(serve('GET', { 'If-Modified-Since': MODIFIED })).toEqual(notModified);
    // If-None-Match decides alone when present.
    expect(serve('GET', { 'If-None-Match': '"zzz"', 'If-Modified-Since': MODIFIED }).status).toBe(
      200
    );
    expect(serve('GET', { 'If-Modified-Since': 'Thu, 01 Jan 2026 03:04:05 GMT' }).status).toBe(200);
    expect(serve('GET', { 'If-Range': '"abc"', Range: 'bytes=0-3' }).status).toBe(206);
    expect(serve('GET', { 'If-Range': '"zzz"', Range: 'bytes=0-3' }).status).toBe(200);
    expect(serve('GET', { 'If-Range': MODIFIED, Range: 'bytes=0-3' }).status).toBe(206);
    expect(serve('GET', { 'If-Match': '"zzz"' })).toEqual({
      status: 412,
      headers: {
        'cache-control': 'private, no-store',
        'content-disposition': 'attachment',
        'content-length': '0',
        'content-type': 'video/mp4',
        etag: '"abc"',
        'last-modified': MODIFIED,
      },
      body: Buffer.alloc(0),
    });
  });

  it("answers Core's own 304 as Go's server sends it", () => {
    // playback.go: Content-Type, ETag, nosniff and Cache-Control set, then WriteHeader(304).
    const headers = goHeaders({
      'Content-Type': 'video/iso.segment',
      ETag: '"abc"',
      'X-Content-Type-Options': 'nosniff',
      'Cache-Control': 'private, max-age=3600, immutable',
    });
    expect(coreEtagMatches('"zzz", W/"abc"', '"abc"')).toBe(true);
    expect(coreEtagMatches('"zzz"', '"abc"')).toBe(false);
    expect(goServerAnswer('GET', 304, headers)).toEqual({
      status: 304,
      headers: {
        'cache-control': 'private, max-age=3600, immutable',
        etag: '"abc"',
        'x-content-type-options': 'nosniff',
      },
      body: null,
    });
  });

  it('parses the three HTTP date formats', () => {
    const expected = Date.UTC(2026, 0, 2, 3, 4, 5) / 1000;
    expect(parseHttpTime(MODIFIED)).toBe(expected);
    expect(parseHttpTime('Friday, 02-Jan-26 03:04:05 GMT')).toBe(expected);
    expect(parseHttpTime('Fri Jan  2 03:04:05 2026')).toBe(expected);
    expect(parseHttpTime('Fri, 31 Feb 2026 03:04:05 GMT')).toBeNull();
    expect(parseHttpTime('yesterday')).toBeNull();
  });
});
