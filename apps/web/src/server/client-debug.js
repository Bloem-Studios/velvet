import express from 'express';

import { addressRateLimit } from './address-rate-limit.js';
import {
  buildViewportBeaconLogEntry,
  logViewportBeacon,
} from '../modules/webxr/server/deovr-request-logging.js';

export const VIEWPORT_BEACON_PATH = '/api/client-debug/viewport';
export const VIEWPORT_BEACON_MAX_BYTES = 2 * 1024;
export const VIEWPORT_BEACONS_PER_MINUTE = 30;

/**
 * Unauthenticated SPA entry beacon (sent before login). It is bounded three ways: a per-client
 * rate limit, a 2 KiB body cap enforced by its own parser, and a log entry built only from
 * allowlisted numeric fields and an allowlisted source name (no free text). Mount it with
 * mountViewportBeacon, before any other body parser. The limit keys on the client address: the
 * socket peer, or the forwarded client only behind VELVET_WEB_TRUSTED_PROXIES.
 */
export function createViewportBeaconRoute({
  log = logViewportBeacon,
  trustedProxies = null,
  rateLimiter = addressRateLimit({
    windowMs: 60 * 1000,
    max: VIEWPORT_BEACONS_PER_MINUTE,
    trustedProxies,
    message: { error: 'Too many requests' },
  }),
} = {}) {
  const parseBody = express.json({
    limit: VIEWPORT_BEACON_MAX_BYTES,
    type: ['application/json', 'text/plain'],
  });

  const handler = (req, res) => {
    if (!req.body || typeof req.body !== 'object' || Array.isArray(req.body)) {
      return res.sendStatus(400);
    }
    log(buildViewportBeaconLogEntry(req.body));
    return res.sendStatus(204);
  };

  // Express identifies error handlers by arity, so `_next` must stay.
  const rejectBody = (error, _req, res, _next) =>
    res.sendStatus(error?.type === 'entity.too.large' ? 413 : 400);

  return [rateLimiter, parseBody, handler, rejectBody];
}

/**
 * Registers the beacon route on the app. Call it before the gateway's global JSON parser: Express
 * matches the route case-insensitively and with a trailing slash, so every alias that reaches the
 * handler is read by the route's own 2 KiB parser, never the 10 MiB one.
 */
export const mountViewportBeacon = (
  app,
  { trustedProxies = null, max = VIEWPORT_BEACONS_PER_MINUTE, log } = {}
) => {
  app.post(
    VIEWPORT_BEACON_PATH,
    ...createViewportBeaconRoute({
      log,
      rateLimiter: addressRateLimit({
        windowMs: 60 * 1000,
        max,
        trustedProxies,
        message: { error: 'Too many requests' },
      }),
    })
  );
};
