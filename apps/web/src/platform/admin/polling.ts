export const ACTIVE_EVENT_POLL_INTERVAL_MS = 1_500;
export const ACTIVE_SCAN_POLL_INTERVAL_MS = 2_500;
export const ACTIVE_SUMMARY_POLL_INTERVAL_MS = 15_000;

export const pollingBackoff = (
  baseIntervalMs: number,
  failureCount: number,
  maximumIntervalMs = 60_000
): number => Math.min(baseIntervalMs * 2 ** Math.max(0, failureCount), maximumIntervalMs);
