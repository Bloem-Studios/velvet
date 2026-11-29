/**
 * Video Chapters Utility
 *
 * Scene chapters come from Velvet Core SceneMarkers (see modules/playback).
 */

export interface Chapter {
  id: string;
  title: string;
  startTime: number; // Start time in seconds
  endTime?: number; // Optional end time in seconds
  thumbnailUrl?: string;
  primary?: boolean; // Primary/featured tag
}

/** Serialize marker ranges as a WebVTT chapters track for the in-app player. */
export function chaptersVtt(chapters: readonly Chapter[], durationSeconds: number): string {
  if (!Number.isFinite(durationSeconds) || durationSeconds <= 0) return '';
  const durationMs = Math.round(durationSeconds * 1000);
  const ordered = chapters
    .filter((chapter) => Number.isFinite(chapter.startTime) && chapter.startTime >= 0)
    .sort((left, right) => left.startTime - right.startTime || left.id.localeCompare(right.id));
  const format = (milliseconds: number) => {
    const hours = Math.floor(milliseconds / 3_600_000);
    const minutes = Math.floor((milliseconds % 3_600_000) / 60_000);
    const seconds = Math.floor((milliseconds % 60_000) / 1000);
    const fraction = milliseconds % 1000;
    return `${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}.${String(fraction).padStart(3, '0')}`;
  };
  let result = 'WEBVTT\n\n';
  for (let index = 0; index < ordered.length; index += 1) {
    const chapter = ordered[index];
    const startMs = Math.round(chapter.startTime * 1000);
    const nextMs = ordered[index + 1]
      ? Math.round(ordered[index + 1].startTime * 1000)
      : durationMs;
    const suppliedEndMs =
      chapter.endTime === undefined ? durationMs : Math.round(chapter.endTime * 1000);
    const endMs = Math.min(durationMs, nextMs, suppliedEndMs);
    const title = chapter.title.replace(/\s+/g, ' ').trim();
    if (!title || startMs >= endMs) continue;
    result += `${format(startMs)} --> ${format(endMs)}\n${title}\n\n`;
  }
  return result === 'WEBVTT\n\n' ? '' : result;
}

/**
 * Format time as mm:ss or hh:mm:ss
 */
export function formatChapterTime(seconds: number): string {
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const secs = Math.floor(seconds % 60);

  if (hours > 0) {
    return `${hours}:${minutes.toString().padStart(2, '0')}:${secs.toString().padStart(2, '0')}`;
  }
  return `${minutes}:${secs.toString().padStart(2, '0')}`;
}
