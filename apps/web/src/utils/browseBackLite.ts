const BROWSE_BACK_LITE_PREFIX = 'browse-back-lite:';
const BROWSE_BACK_LITE_MAX_AGE_MS = 15 * 60 * 1000;

type RouteLocation = {
  pathname: string;
  search?: string;
};

type StoredBrowseBackLiteEntry = {
  scrollTop: number;
  savedAt: number;
};

const BROWSE_BACK_LITE_PATHS = new Set([
  '/',
  '/scenes',
  '/search',
  '/collection',
  '/favorites',
  '/performers',
  '/studios',
  '/categories',
  '/tags',
  '/galleries',
  '/playlists',
]);

const BROWSE_BACK_LITE_DETAIL_PATHS = [
  /^\/performer\/[^/]+$/,
  /^\/studio\/[^/]+$/,
  /^\/playlist\/[^/]+$/,
];

const getBrowseBackLiteKey = ({ pathname, search = '' }: RouteLocation) =>
  `${BROWSE_BACK_LITE_PREFIX}${pathname}${search}`;

export const isBrowseBackLitePath = (pathname: string) =>
  BROWSE_BACK_LITE_PATHS.has(pathname) ||
  BROWSE_BACK_LITE_DETAIL_PATHS.some((pattern) => pattern.test(pathname));

export const saveBrowseBackLitePosition = (
  location: RouteLocation,
  scrollTop: number,
  now = Date.now()
) => {
  if (!isBrowseBackLitePath(location.pathname)) return;

  localStorage.setItem(
    getBrowseBackLiteKey(location),
    JSON.stringify({ scrollTop, savedAt: now } satisfies StoredBrowseBackLiteEntry)
  );
};

export const clearBrowseBackLitePosition = (location: RouteLocation) => {
  localStorage.removeItem(getBrowseBackLiteKey(location));
};

export const readBrowseBackLitePosition = (location: RouteLocation, now = Date.now()) => {
  const key = getBrowseBackLiteKey(location);
  const raw = localStorage.getItem(key);

  if (!raw) return null;

  try {
    const parsed = JSON.parse(raw) as StoredBrowseBackLiteEntry;
    if (typeof parsed.scrollTop !== 'number' || typeof parsed.savedAt !== 'number') {
      localStorage.removeItem(key);
      return null;
    }

    if (now - parsed.savedAt > BROWSE_BACK_LITE_MAX_AGE_MS) {
      localStorage.removeItem(key);
      return null;
    }

    return parsed.scrollTop;
  } catch {
    localStorage.removeItem(key);
    return null;
  }
};

export const consumeBrowseBackLitePosition = (location: RouteLocation, now = Date.now()) => {
  const scrollTop = readBrowseBackLitePosition(location, now);

  if (scrollTop !== null) {
    clearBrowseBackLitePosition(location);
  }

  return scrollTop;
};
