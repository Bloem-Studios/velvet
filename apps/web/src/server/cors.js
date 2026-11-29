/**
 * CORS headers for the few routes that answer cross-origin callers.
 *
 * Only origins listed in `ALLOWED_ORIGINS` are reflected (with credentials). Same-origin
 * browser requests need no CORS headers, so with no configured origins nothing is reflected —
 * in every auth mode. Arbitrary `Origin` values are never echoed back.
 */
export const parseAllowedOrigins = (value = '') =>
  String(value)
    .split(',')
    .map((origin) => origin.trim())
    .filter(Boolean);

export function createCorsHeaderSetter({ allowedOrigins = [] } = {}) {
  const allowed = new Set(allowedOrigins);
  return (req, res) => {
    const origin = req.headers.origin;
    if (typeof origin === 'string' && allowed.has(origin)) {
      res.setHeader('Access-Control-Allow-Origin', origin);
      res.setHeader('Access-Control-Allow-Credentials', 'true');
      res.setHeader('Vary', 'Origin');
    }
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, PUT, DELETE, OPTIONS');
    res.setHeader(
      'Access-Control-Allow-Headers',
      'Origin, X-Requested-With, Content-Type, Accept, Authorization, Range'
    );
    res.setHeader(
      'Access-Control-Expose-Headers',
      'Accept-Ranges, Content-Encoding, Content-Length, Content-Range, Content-Type'
    );
  };
}
