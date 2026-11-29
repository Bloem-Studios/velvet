import express from 'express';

import { addressRateLimit } from './address-rate-limit.js';
import { logWarn } from './logger.js';

export const CSP_REPORT_PATH = '/api/csp-report';
export const CSP_REPORT_MAX_BYTES = 8 * 1024;

/**
 * Trusted Types, report-only. Browsers that support it report each DOM-XSS sink a
 * plain string reaches, and block nothing; the others ignore the header. Enforcing moves this
 * directive into the main policy (server-security.js), and only after a clean report period.
 */
export const TRUSTED_TYPES_REPORT_ONLY_POLICY = `require-trusted-types-for 'script'; report-uri ${CSP_REPORT_PATH}`;

export const trustedTypesReportOnly = (_req, res, next) => {
  res.setHeader('Content-Security-Policy-Report-Only', TRUSTED_TYPES_REPORT_ONLY_POLICY);
  next();
};

const MAX_FIELD_LENGTH = 200;
const MAX_REPORTS_PER_REQUEST = 10;

// Control characters and line separators become spaces, so one report is one log line. That
// covers C0, DEL and C1 (including NEL, U+0085), and U+2028/U+2029, which JSON.stringify leaves
// raw.
const isControlCharacter = (character) => {
  const code = character.charCodeAt(0);
  return code < 0x20 || (code >= 0x7f && code <= 0x9f) || code === 0x2028 || code === 0x2029;
};

const cleanText = (value) =>
  typeof value === 'string' && value
    ? Array.from(value.slice(0, MAX_FIELD_LENGTH), (character) =>
        isControlCharacter(character) ? ' ' : character
      ).join('')
    : undefined;

// URLs lose their query and fragment, which can carry tokens.
const cleanUrl = (value) => {
  const text = cleanText(value);
  if (!text) return undefined;
  try {
    const url = new URL(text);
    return `${url.origin}${url.pathname}`.slice(0, MAX_FIELD_LENGTH);
  } catch {
    return text.split(/[?#]/)[0];
  }
};

const cleanNumber = (value) =>
  Number.isInteger(value) && value >= 0 && value < 10_000_000 ? value : undefined;

const withoutEmpty = (entry) =>
  Object.fromEntries(Object.entries(entry).filter(([, value]) => value !== undefined));

/**
 * Log entries for a CSP report body: the legacy `report-uri` shape (`{ "csp-report": {...} }`)
 * or a Reporting API batch. Only allowlisted fields are kept; the script sample, which can hold
 * page content, is dropped.
 */
export function buildCspReportLogEntries(body) {
  const reports = Array.isArray(body)
    ? body.filter((report) => report?.type === 'csp-violation').map((report) => report.body)
    : [body?.['csp-report']];
  return reports
    .filter((report) => report && typeof report === 'object' && !Array.isArray(report))
    .slice(0, MAX_REPORTS_PER_REQUEST)
    .map((report) =>
      withoutEmpty({
        effectiveDirective: cleanText(report['effective-directive'] ?? report.effectiveDirective),
        blockedUri: cleanUrl(report['blocked-uri'] ?? report.blockedURL),
        documentUri: cleanUrl(report['document-uri'] ?? report.documentURL),
        sourceFile: cleanUrl(report['source-file'] ?? report.sourceFile),
        lineNumber: cleanNumber(report['line-number'] ?? report.lineNumber),
        columnNumber: cleanNumber(report['column-number'] ?? report.columnNumber),
        disposition: cleanText(report.disposition),
      })
    );
}

const logCspReport = (entry) => logWarn('Content-Security-Policy report', entry);

export const CSP_REPORTS_PER_MINUTE = 30;

/**
 * Reports per client address and minute. The address is the direct TCP peer, or the forwarded
 * client only behind an explicitly trusted proxy (VELVET_WEB_TRUSTED_PROXIES), as for the PIN
 * limiter (client-address.js), never req.ip.
 */
export const createCspReportRateLimiter = ({
  trustedProxies = null,
  max = CSP_REPORTS_PER_MINUTE,
} = {}) =>
  addressRateLimit({
    windowMs: 60 * 1000,
    max,
    trustedProxies,
    message: { error: 'Too many requests' },
  });

/**
 * Unauthenticated CSP report endpoint (browsers send reports before sign-in too). Bounded like
 * the viewport beacon: a per-client rate limit, its own small body cap, and log entries built
 * only from allowlisted fields. Mount it with mountCspReports, before any other body parser.
 */
export function createCspReportRoute({
  log = logCspReport,
  trustedProxies = null,
  rateLimiter = createCspReportRateLimiter({ trustedProxies }),
} = {}) {
  const parseBody = express.json({
    limit: CSP_REPORT_MAX_BYTES,
    type: ['application/csp-report', 'application/reports+json', 'application/json'],
  });

  const handler = (req, res) => {
    const entries = buildCspReportLogEntries(req.body);
    if (entries.length === 0) return res.sendStatus(400);
    entries.forEach((entry) => log(entry));
    return res.sendStatus(204);
  };

  // Express identifies error handlers by arity, so `_next` must stay.
  const rejectBody = (error, _req, res, _next) =>
    res.sendStatus(error?.type === 'entity.too.large' ? 413 : 400);

  return [rateLimiter, parseBody, handler, rejectBody];
}

/**
 * Registers the report route on the app. Call it before the gateway's global JSON parser: Express
 * matches the route case-insensitively and with a trailing slash, so every alias that reaches the
 * handler is read by the route's own 8 KiB parser, never the 10 MiB one.
 */
export const mountCspReports = (app, { trustedProxies = null, max, log } = {}) => {
  app.post(
    CSP_REPORT_PATH,
    ...createCspReportRoute({
      log,
      rateLimiter: createCspReportRateLimiter({ trustedProxies, max }),
    })
  );
};
