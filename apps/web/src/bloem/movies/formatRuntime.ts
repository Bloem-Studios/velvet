/** A runtime for a poster card: 3780000 -> "1h 03m", 2700000 -> "45m". Empty when unknown. */
export const formatRuntime = (ms: number | null | undefined): string => {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return '';
  const totalMinutes = Math.round(ms / 60_000);
  if (totalMinutes <= 0) return '';
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  return hours > 0 ? `${hours}h ${String(minutes).padStart(2, '0')}m` : `${minutes}m`;
};
