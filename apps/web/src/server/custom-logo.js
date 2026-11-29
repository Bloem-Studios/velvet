import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

// The only URL path that ever serves the operator logo. The file path comes only from
// configuration (VELVET_CUSTOM_LOGO); nothing in a request selects or changes it.
export const CUSTOM_LOGO_ROUTE = '/branding/logo';
export const CUSTOM_LOGO_MAX_BYTES = 512 * 1024;
// Sent with every logo response. Inside an <img>, SVG scripts never run. When the SVG is opened
// directly, this blocks every subresource and sandboxes the document (no scripts, no forms).
export const CUSTOM_LOGO_CONTENT_SECURITY_POLICY =
  "default-src 'none'; style-src 'unsafe-inline'; sandbox";

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
const SVG_ROOT_TAG = /^<svg(?=[\s/>])[^>]*>/;
const SVG_NAMESPACE_ATTRIBUTE = /\sxmlns\s*=\s*(["'])http:\/\/www\.w3\.org\/2000\/svg\1/;
const URL_SCHEME = /^[a-z][a-z0-9+.-]*:/i;

const decodeUtf8 = (buffer) => {
  try {
    // Fatal decoding rejects invalid UTF-8; a leading BOM is removed.
    return new TextDecoder('utf-8', { fatal: true }).decode(buffer);
  } catch {
    return null;
  }
};

// Skips whitespace, the XML declaration, processing instructions, and comments before the root
// element. A DOCTYPE is deliberately not skipped, so documents that declare entities fail.
const skipSvgProlog = (text) => {
  let rest = text;
  for (;;) {
    rest = rest.replace(/^\s+/, '');
    const terminator = rest.startsWith('<?') ? '?>' : rest.startsWith('<!--') ? '-->' : null;
    if (!terminator) return rest;
    const end = rest.indexOf(terminator);
    if (end === -1) return '';
    rest = rest.slice(end + terminator.length);
  }
};

const isSvgDocument = (buffer) => {
  const text = decodeUtf8(buffer);
  if (text === null) return false;
  const rootTag = skipSvgProlog(text).match(SVG_ROOT_TAG);
  return rootTag !== null && SVG_NAMESPACE_ATTRIBUTE.test(rootTag[0]);
};

export const detectCustomLogoType = (buffer) => {
  if (
    buffer.length >= PNG_SIGNATURE.length &&
    buffer.subarray(0, PNG_SIGNATURE.length).equals(PNG_SIGNATURE)
  ) {
    return 'image/png';
  }
  if (
    buffer.length >= 12 &&
    buffer.toString('latin1', 0, 4) === 'RIFF' &&
    buffer.toString('latin1', 8, 12) === 'WEBP'
  ) {
    return 'image/webp';
  }
  if (isSvgDocument(buffer)) return 'image/svg+xml';
  return null;
};

/**
 * @typedef {{ buffer: Buffer, contentType: string, etag: string, version: string }} CustomLogo
 */

/**
 * Validates VELVET_CUSTOM_LOGO once at startup. Any problem is logged and disables the logo;
 * this never throws, so a bad logo cannot stop the gateway.
 * @param {string | undefined} configuredPath
 * @param {{ logError?: (message: string) => void }} [options]
 * @returns {CustomLogo | null}
 */
export const loadCustomLogo = (configuredPath, { logError = () => {} } = {}) => {
  if (typeof configuredPath !== 'string' || configuredPath.trim() === '') return null;
  const filePath = configuredPath.trim();
  const reject = (reason) => {
    logError(`VELVET_CUSTOM_LOGO ignored: ${reason}. Web shows the Velvet mark.`);
    return null;
  };

  if (URL_SCHEME.test(filePath) || filePath.startsWith('//')) {
    return reject('URLs are not accepted; set an absolute path to a file on a read-only mount');
  }
  if (!path.isAbsolute(filePath)) return reject('the path must be absolute');

  let stats;
  try {
    stats = fs.statSync(filePath);
  } catch {
    return reject('the file cannot be read');
  }
  if (!stats.isFile()) return reject('the path is not a regular file');
  if (stats.size === 0) return reject('the file is empty');
  if (stats.size > CUSTOM_LOGO_MAX_BYTES) return reject('the file exceeds 512 KiB');

  let buffer;
  try {
    buffer = fs.readFileSync(filePath);
  } catch {
    return reject('the file cannot be read');
  }
  // The file may change between stat and read; judge the bytes actually held.
  if (buffer.length === 0 || buffer.length > CUSTOM_LOGO_MAX_BYTES) {
    return reject('the file is empty or exceeds 512 KiB');
  }

  const contentType = detectCustomLogoType(buffer);
  if (!contentType) return reject('the file is not a PNG, SVG, or WebP image');

  const digest = crypto.createHash('sha256').update(buffer).digest('hex');
  return { buffer, contentType, etag: `"${digest}"`, version: digest.slice(0, 16) };
};

/**
 * Serves the logo validated at startup from memory. Missing or disabled logos answer 404.
 * @param {CustomLogo | null} logo
 */
export const createCustomLogoRoute = (logo) => (req, res) => {
  res.setHeader('X-Content-Type-Options', 'nosniff');
  if (!logo) {
    res.setHeader('Cache-Control', 'no-store');
    return res.status(404).type('text/plain').send('Not found');
  }

  res.setHeader('Content-Security-Policy', CUSTOM_LOGO_CONTENT_SECURITY_POLICY);
  res.setHeader('ETag', logo.etag);
  // Runtime config links `?v=<content hash>`, so only that exact URL is cached for good.
  res.setHeader(
    'Cache-Control',
    req.query.v === logo.version ? 'public, max-age=31536000, immutable' : 'no-cache'
  );
  if (req.headers['if-none-match'] === logo.etag) return res.status(304).end();

  res.setHeader('Content-Type', logo.contentType);
  res.setHeader('Content-Length', String(logo.buffer.length));
  return res.status(200).end(logo.buffer);
};
