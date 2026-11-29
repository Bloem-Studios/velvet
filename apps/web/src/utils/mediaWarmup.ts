const MEDIA_WARMUP_TTL_MS = 30_000;
const MEDIA_WARMUP_TIMEOUT_MS = 2_500;
const warmedMediaUrls = new Map<string, number>();

const normalizeWarmupUrl = (src: string): string | null => {
  if (typeof window === 'undefined') return null;
  if (!src || typeof src !== 'string') return null;

  try {
    const url = new URL(src, window.location.origin);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') {
      return null;
    }

    return url.toString();
  } catch {
    return null;
  }
};

export const warmMediaSource = (src: string | null | undefined): void => {
  if (typeof fetch !== 'function') return;

  const url = normalizeWarmupUrl(src || '');
  if (!url) return;

  const now = Date.now();
  const lastWarmup = warmedMediaUrls.get(url) || 0;
  if (now - lastWarmup < MEDIA_WARMUP_TTL_MS) {
    return;
  }

  warmedMediaUrls.set(url, now);

  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), MEDIA_WARMUP_TIMEOUT_MS);

  fetch(url, {
    method: 'GET',
    headers: { Range: 'bytes=0-1' },
    cache: 'force-cache',
    credentials: 'same-origin',
    signal: controller.signal,
  })
    .then((response) => response.body?.cancel())
    .catch(() => undefined)
    .finally(() => window.clearTimeout(timeout));
};

export const resetMediaWarmupCacheForTests = (): void => {
  warmedMediaUrls.clear();
};
