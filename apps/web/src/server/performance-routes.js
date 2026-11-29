import express from 'express';

// Numbers-only client journey timings (POST, any catalog reader). Velvet Server validates the
// batch; the gateway bounds it to 16 KiB with its own parser, so the 10 MB global JSON parser
// must skip this path.
export const PERFORMANCE_JOURNEY_TIMINGS_PATH = '/api/v1/performance/journey-timings';
export const PERFORMANCE_JOURNEY_TIMINGS_MAX_BYTES = 16 * 1024;

export const createJourneyTimingsBodyParser = () => {
  const parseBody = express.json({ limit: PERFORMANCE_JOURNEY_TIMINGS_MAX_BYTES });
  // Express identifies error handlers by arity, so `_next` must stay.
  const rejectBody = (error, req, res, _next) => {
    const tooLarge = error?.type === 'entity.too.large';
    res.setHeader('Cache-Control', 'no-store');
    return res.status(tooLarge ? 413 : 400).json({
      error: {
        code: tooLarge ? 'payload_too_large' : 'invalid_request',
        message: tooLarge ? 'Request body is too large.' : 'Request body is not valid JSON.',
        requestId: req.requestId || '',
      },
    });
  };
  return [parseBody, rejectBody];
};
