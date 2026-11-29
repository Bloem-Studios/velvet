/**
 * Structured JSON logger.
 *
 * Errors only by default, plus startup notices (configuration the operator should always see, such
 * as the gateway trust mode; never request data). LOG_LEVEL=warn|info|debug is a debugging aid that
 * adds quieter lines; it is not meant to stay raised in production. Every level goes through the same redaction:
 * tokens, credentials, cookies, email addresses, and subject/session identifiers are never written.
 */

import crypto from 'crypto';

import { BEARER_PATH_SEGMENT } from './bearer-path-segments.js';

// Generate unique request ID
export function generateRequestId() {
  return crypto.randomBytes(8).toString('hex');
}

export const LogLevel = {
  NOTICE: 'notice',
  ERROR: 'error',
  WARN: 'warn',
  INFO: 'info',
  DEBUG: 'debug',
};

const LEVEL_RANK = { notice: 0, error: 0, warn: 1, info: 2, debug: 3 };

// Read on every call so the level follows the environment the process was started with.
function configuredLevelRank() {
  const configured = String(process.env.LOG_LEVEL ?? '')
    .trim()
    .toLowerCase();
  return LEVEL_RANK[configured] ?? LEVEL_RANK.error;
}

export function shouldLog(level) {
  const rank = LEVEL_RANK[String(level).toLowerCase()];
  return rank !== undefined && rank <= configuredLevelRank();
}

// Sanitize sensitive data from log output
function sanitizeValue(val) {
  if (typeof val !== 'string') return val;

  // Redact API keys
  let sanitized = val.replace(/apikey=[^&\s]+/gi, 'apikey=***REDACTED***');
  sanitized = sanitized.replace(/ApiKey['":\s]+[^'"\s,}]+/gi, 'ApiKey: ***REDACTED***');

  // Redact credentials carried in query strings (DeoVR `token`, Jellyfin `api_key`, play grants)
  sanitized = sanitized.replace(
    /([?&;](?:token|api_key|playSessionId|grant)=)[^&\s#'"]+/gi,
    '$1***REDACTED***'
  );

  // Redact bearer grants carried in a path segment (bearer-path-segments.js): DeoVR media, Core's
  // playback grants and external playback grants.
  sanitized = sanitized.replace(BEARER_PATH_SEGMENT, '$1***REDACTED***');

  // Redact tokens and secrets
  sanitized = sanitized.replace(/token['":=\s]+[^'"\s,}&]+/gi, 'token: ***REDACTED***');
  sanitized = sanitized.replace(/secret['":=\s]+[^'"\s,}&]+/gi, 'secret: ***REDACTED***');
  sanitized = sanitized.replace(/Bearer\s+[^\s]+/gi, 'Bearer ***REDACTED***');

  // Mask full URLs that may contain secrets in query params
  sanitized = sanitized.replace(/(https?:\/\/[^?]+)\?[^\s]+/gi, '$1?***');

  // Redact email addresses
  sanitized = sanitized.replace(/[^\s@'"<>(),;:]+@[^\s@'"<>(),;:]+\.[a-z]{2,}/gi, '***EMAIL***');

  return sanitized;
}

// Fields whose values identify a person or grant access, whatever their content.
const SENSITIVE_KEY =
  /token|secret|password|passwd|authorization|cookie|api_?key|credential|email|^sub$|^sid$|subject|session_?id|^user_?id$|^username$/i;

function sanitizeMeta(value, depth = 0) {
  if (typeof value === 'string') return sanitizeValue(value);
  if (value instanceof Error) return sanitizeValue(value.message);
  if (value === null || typeof value !== 'object' || depth > 4) return value;
  if (Array.isArray(value)) return value.map((item) => sanitizeMeta(item, depth + 1));
  const sanitized = {};
  for (const [key, item] of Object.entries(value)) {
    sanitized[key] =
      SENSITIVE_KEY.test(key) && item != null ? '***REDACTED***' : sanitizeMeta(item, depth + 1);
  }
  return sanitized;
}

/**
 * Create a structured log entry
 */
function createLogEntry(level, message, meta = {}) {
  return {
    timestamp: new Date().toISOString(),
    level,
    message: sanitizeValue(String(message)),
    ...sanitizeMeta(meta),
  };
}

const CONSOLE_METHOD = { notice: 'log', error: 'error', warn: 'warn', info: 'log', debug: 'log' };

function write(level, message, meta) {
  if (!shouldLog(level)) return;
  // Callers often pass `logger.error('msg:', err.message)`; keep the detail as `data`.
  if (meta != null && (typeof meta !== 'object' || Array.isArray(meta) || meta instanceof Error)) {
    meta = { data: meta };
  }
  const entry = createLogEntry(level, message, meta ?? {});
  console[CONSOLE_METHOD[level]](JSON.stringify(entry));
}

/** Log an info message (LOG_LEVEL=info or debug). */
export function logInfo(message, meta = {}) {
  write(LogLevel.INFO, message, meta);
}

/** Log a warning (LOG_LEVEL=warn, info, or debug). */
export function logWarn(message, meta = {}) {
  write(LogLevel.WARN, message, meta);
}

/** Log a startup notice (always): configuration the operator should see, never request data. */
export function logNotice(message, meta = {}) {
  write(LogLevel.NOTICE, message, meta);
}

/** Log an error (always). */
export function logError(message, meta = {}) {
  write(LogLevel.ERROR, message, meta);
}

/** Log a debug message (LOG_LEVEL=debug). */
export function logDebug(message, meta = {}) {
  write(LogLevel.DEBUG, message, meta);
}

/**
 * Log HTTP request/response: 5xx always, 4xx at warn, everything else at debug.
 */
export function logRequest(method, route, status, durationMs, meta = {}) {
  if (typeof status !== 'number') return;
  const level = status >= 500 ? LogLevel.ERROR : status >= 400 ? LogLevel.WARN : LogLevel.DEBUG;
  write(level, `${method} ${route}`, {
    method,
    route,
    status,
    duration_ms: durationMs,
    ...meta,
  });
}

/**
 * Express middleware to add request ID and logging
 */
export function requestLogger(req, res, next) {
  // Add request ID to request object
  req.requestId = generateRequestId();
  req.startTime = Date.now();

  // Log once at response completion to avoid duplicate json/send lines.
  res.once('finish', () => {
    const duration = Date.now() - req.startTime;
    const contentLength = res.getHeader('content-length');
    const parsedResponseSize = Number(contentLength);

    logRequest(req.method, req.path, res.statusCode, duration, {
      request_id: req.requestId,
      response_size: Number.isFinite(parsedResponseSize) ? parsedResponseSize : undefined,
    });
  });

  next();
}

// Export a structured logger object. Only .error writes unless LOG_LEVEL is raised.
export default {
  notice: logNotice,
  info: logInfo,
  warn: logWarn,
  error: logError,
  debug: logDebug,
  request: logRequest,
  middleware: requestLogger,
  generateRequestId,
};
