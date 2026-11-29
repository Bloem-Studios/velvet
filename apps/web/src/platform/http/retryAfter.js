/**
 * Parse only HTTP retry timing, never arbitrary upstream header content.
 * @param {string | null | undefined} value
 * @returns {{ value: string, delayMs: number } | undefined}
 */
export function parseRetryAfter(value) {
  if (typeof value !== 'string') return undefined;
  const normalized = value.trim();
  if (/^\d+$/.test(normalized)) {
    return { value: normalized, delayMs: Number(normalized) * 1000 };
  }
  const date = new Date(normalized);
  // Exact round-trip rejects lenient Date parsing (and impossible calendar dates).
  if (normalized.length === 29 && date.toUTCString() === normalized) {
    return { value: normalized, delayMs: Math.max(0, date.getTime() - Date.now()) };
  }
  return undefined;
}
