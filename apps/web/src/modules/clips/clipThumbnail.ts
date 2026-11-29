import type { ClipRange } from './clipRange';

/**
 * A saved clip's thumbnail is the frame at its start. The server keys it by the
 * scene and the moment only, never by the clip, so every clip at one moment shares one image. It
 * is made on the first view; until then the server answers not-ready, never cached. An invalid
 * start has no URL.
 */
export const clipThumbnailUrl = ({
  sceneId,
  startMs,
}: { sceneId: string } & Pick<ClipRange, 'startMs'>): string | null =>
  // A start that is not a moment of the scene has no frame: the slot keeps its placeholder rather
  // than asking for another moment's (a negative start is not the scene's first frame).
  Number.isFinite(startMs) && startMs >= 0
    ? `/api/v1/scenes/${encodeURIComponent(sceneId)}/clip-thumbnails/${Math.floor(startMs)}`
    : null;

/** How long a thumbnail slot waits before each new try of a thumbnail that is not ready yet. */
export const CLIP_THUMBNAIL_RETRY_DELAYS_MS: readonly number[] = [2_000, 4_000, 8_000, 16_000];
