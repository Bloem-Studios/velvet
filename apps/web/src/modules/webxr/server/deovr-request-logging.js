// Allowlist, not a denylist: DeoVR deep links carry `?token=username:code` and must never reach
// logs. Any query key not listed here (token, api_key, playSessionId, grants...) is dropped.
const SAFE_QUERY_KEYS = ['viewport', 'screen', 'dpr'];
const BEACON_SOURCES = new Set(['spa-entry-beacon', 'app-entry-beacon']);
const MAX_DIMENSION = 20_000;
const MAX_DPR = 10;

function getHeader(req, name) {
  return req?.headers?.[name] ?? null;
}

function getSanitizedPath(req) {
  const originalUrl = req?.originalUrl || '';
  const queryStart = originalUrl.indexOf('?');
  const fallbackPath = queryStart >= 0 ? originalUrl.slice(0, queryStart) : originalUrl;
  const basePath = req?.path || fallbackPath;
  const params = new URLSearchParams();

  for (const key of SAFE_QUERY_KEYS) {
    const value = req?.query?.[key];
    if (typeof value === 'string' && value.length > 0) {
      params.set(key, value);
    }
  }

  const query = params.toString();
  return query ? `${basePath}?${query}` : basePath;
}

export function buildBrowserRequestLogEntry(req, options = {}) {
  return {
    source: options.source || 'browser',
    method: req?.method || '',
    path: getSanitizedPath(req),
    ip: req?.ip || '',
    userAgent: getHeader(req, 'user-agent') || '',
    browserHints: {
      secChUa: getHeader(req, 'sec-ch-ua'),
      secChUaPlatform: getHeader(req, 'sec-ch-ua-platform'),
      secChUaMobile: getHeader(req, 'sec-ch-ua-mobile'),
    },
    clientViewport: req?.query?.viewport || null,
    clientScreen: req?.query?.screen || null,
    clientDpr: req?.query?.dpr || null,
  };
}

const parseDimensions = (value) => {
  const match = typeof value === 'string' ? value.match(/^(\d{1,5})x(\d{1,5})$/) : null;
  if (!match) return [null, null];
  const width = Number(match[1]);
  const height = Number(match[2]);
  return width <= MAX_DIMENSION && height <= MAX_DIMENSION ? [width, height] : [null, null];
};

const parseDpr = (value) => {
  const dpr = typeof value === 'number' ? value : Number.parseFloat(String(value ?? ''));
  return Number.isFinite(dpr) && dpr > 0 && dpr <= MAX_DPR ? Math.round(dpr * 100) / 100 : null;
};

// The viewport beacon is unauthenticated, so only bounded numeric fields (plus a fixed source
// label) are ever recorded. Free-form client strings — paths that may carry `?token=`, user
// agents, client hints, referers — are discarded.
export function buildViewportBeaconLogEntry(payload) {
  const [viewportWidth, viewportHeight] = parseDimensions(payload?.viewport);
  const [screenWidth, screenHeight] = parseDimensions(payload?.screen);
  return {
    source: BEACON_SOURCES.has(payload?.source) ? payload.source : 'browser-viewport',
    viewportWidth,
    viewportHeight,
    screenWidth,
    screenHeight,
    dpr: parseDpr(payload?.dpr),
  };
}

export function logBrowserRequest() {
  // Only actual errors are logged in this app. Browser request logging disabled.
  return;
}

export function logViewportBeacon() {
  // Only actual errors are logged. Disabled.
  return;
}

export const buildDeoVRRequestLogEntry = buildBrowserRequestLogEntry;
export const logDeoVRRequest = logBrowserRequest;
