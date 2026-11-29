import type { PlaybackTimedActionResource } from '../../../platform/velvet/generated/types.gen';

/**
 * A timed-action track as Core sends it in a playback session (PlaybackTimedActionResource in the
 * SDK generated from apps/server/api/openapi.yaml). `satisfies` makes `npm run typecheck` fail when
 * Core renames, adds or removes a field, so the script readers (immersive-playback.js, for DeoVR
 * and the Hub) are tested against Core's real shape.
 */
export const coreTimedActionTrack = {
  assetId: '66666666-6666-4666-8666-666666666666',
  axis: 'stroke',
  url: '/api/v1/playback-sessions/session-1/resources/script-1',
  contentType: 'application/prs.funscript+json',
  checksumSha256: '0'.repeat(64),
  sizeBytes: 1024,
  bindingOffsetMs: 0,
  parserVersion: '1',
  detectedVersion: '1.0',
} satisfies PlaybackTimedActionResource;
