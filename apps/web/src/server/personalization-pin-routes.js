import express from 'express';

// The personalization PIN is Velvet Server configuration. The gateway only forwards
// the two account operations; it bounds the verify body with its own parser, so the 10 MB global
// JSON parser must skip this path, and it never logs or echoes a body it cannot parse.
export const PERSONALIZATION_PIN_VERIFY_PATH = '/api/v1/account/personalization-pin/verify';
export const PERSONALIZATION_PIN_MAX_BODY_BYTES = 1024;

export const createPersonalizationPinBodyParser = () => {
  const parseBody = express.json({ limit: PERSONALIZATION_PIN_MAX_BODY_BYTES, strict: true });
  // Express identifies error handlers by arity, so `_next` must stay. The parser error carries the
  // raw body, so it is answered here and never reaches a logger or the default error handler.
  const rejectBody = (error, req, res, _next) => {
    const tooLarge = error?.type === 'entity.too.large';
    res.setHeader('Cache-Control', 'no-store');
    return res.status(tooLarge ? 413 : 400).json({
      error: {
        code: tooLarge ? 'payload_too_large' : 'invalid_request',
        message: tooLarge ? 'Request body is too large.' : 'The request must carry a PIN.',
        requestId: req.requestId || '',
      },
    });
  };
  return [parseBody, rejectBody];
};

const RETIRED_GATEWAY_PIN = 'STEALTH_PIN';

// The gateway once read its own PIN. A leftover setting is reported by name at startup, never
// by value, and never read as a fallback.
export const retiredGatewayPinWarning = (env) =>
  typeof env[RETIRED_GATEWAY_PIN] === 'string' && env[RETIRED_GATEWAY_PIN].trim() !== ''
    ? `${RETIRED_GATEWAY_PIN} is set but Web no longer reads it. Set VELVET_PERSONALIZATION_PIN ` +
      '(or VELVET_PERSONALIZATION_PIN_FILE) on Velvet Server instead, then remove ' +
      `${RETIRED_GATEWAY_PIN} from the Web environment.`
    : null;
