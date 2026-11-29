import { addressRateLimit } from './address-rate-limit.js';
import { parseTrustedProxies } from './pin-client-address.js';
import { gatewayRouteFor } from './velvet-gateway-routes.js';

// Velvet Server API requests take their budget from the gateway route table. The remaining
// patterns are Web's own runtime endpoints, which are not Velvet Server operations.
const PLAYBACK_READ = /^\/api\/(?:config|plugins)$/;
const isPlaybackDependency = (request) => {
  const pathname = request.originalUrl.split('?', 1)[0];
  if (pathname.startsWith('/api/v1/')) return gatewayRouteFor(request)?.admission === 'playback';
  const { method } = request;
  return (method === 'GET' || method === 'HEAD') && PLAYBACK_READ.test(pathname);
};

const isPersonalizationPinVerify = (request) =>
  request.originalUrl.startsWith('/api/v1/') &&
  gatewayRouteFor(request)?.admission === 'personalizationPin';

const isDeviceApproval = (request) =>
  request.originalUrl.startsWith('/api/v1/') &&
  gatewayRouteFor(request)?.admission === 'deviceApproval';

// Personalization PIN verify attempts per client address. Velvet Server budgets incorrect PINs
// per principal and does not charge its own address budget to the gateway, so this is the
// per-address cap for everything the gateway forwards. Counts every attempt, right or wrong. The
// address is the direct TCP peer, or the forwarded client only behind an explicitly trusted proxy
// (pin-client-address.js), never req.ip.
export const PERSONALIZATION_PIN_ADDRESS_ATTEMPTS = 30;
export const PERSONALIZATION_PIN_ADDRESS_WINDOW_MS = 15 * 60_000;

// QuickConnect approvals (the six-digit code a TV shows) per client address. Velvet Server budgets
// them per account and leaves the per-address budget of gateway requests to this one, as for PINs.
// Matches Core's own per-address budget for direct callers.
export const DEVICE_APPROVAL_ADDRESS_ATTEMPTS = 30;
export const DEVICE_APPROVAL_ADDRESS_WINDOW_MS = 15 * 60_000;

export const createApiRateLimiter = ({
  browseMax = 300,
  playbackMax = 300,
  personalizationPinMax = PERSONALIZATION_PIN_ADDRESS_ATTEMPTS,
  personalizationPinWindowMs = PERSONALIZATION_PIN_ADDRESS_WINDOW_MS,
  deviceApprovalMax = DEVICE_APPROVAL_ADDRESS_ATTEMPTS,
  deviceApprovalWindowMs = DEVICE_APPROVAL_ADDRESS_WINDOW_MS,
  // The gateway's parsed VELVET_WEB_TRUSTED_PROXIES list, or the setting's text.
  trustedProxies = '',
} = {}) => {
  const pinTrustedProxies =
    typeof trustedProxies === 'string' ? parseTrustedProxies(trustedProxies) : trustedProxies;
  // Browse and playback budgets use the same client address as the PIN budget.
  const limiter = (max) =>
    addressRateLimit({
      windowMs: 60_000,
      max,
      trustedProxies: pinTrustedProxies,
      message: { error: 'Too many requests, please try again later' },
    });
  const browse = limiter(browseMax);
  const playback = limiter(playbackMax);
  const personalizationPin = addressRateLimit({
    windowMs: personalizationPinWindowMs,
    max: personalizationPinMax,
    trustedProxies: pinTrustedProxies,
    handler: (request, response, _next, options) => {
      response.setHeader('Cache-Control', 'no-store');
      response.status(options.statusCode).json({
        error: {
          code: 'personalization_pin_rate_limited',
          message: 'Too many PIN attempts; retry later.',
          requestId: request.requestId || '',
        },
      });
    },
  });
  const deviceApproval = addressRateLimit({
    windowMs: deviceApprovalWindowMs,
    max: deviceApprovalMax,
    trustedProxies: pinTrustedProxies,
    handler: (request, response, _next, options) => {
      response.setHeader('Cache-Control', 'no-store');
      response.status(options.statusCode).json({
        error: {
          code: 'quick_connect_rate_limited',
          message: 'Too many codes were entered; retry later.',
          requestId: request.requestId || '',
        },
      });
    },
  });
  // Route semantics select an independent budget, never grant authorization.
  // Keep upstream policy/ownership checks and the caller's auth middleware intact.
  return (request, response, next) => {
    if (isPersonalizationPinVerify(request)) {
      // The verify budget applies on top of the browse budget.
      return browse(request, response, (error) =>
        error ? next(error) : personalizationPin(request, response, next)
      );
    }
    if (isDeviceApproval(request)) {
      return browse(request, response, (error) =>
        error ? next(error) : deviceApproval(request, response, next)
      );
    }
    return (isPlaybackDependency(request) ? playback : browse)(request, response, next);
  };
};
