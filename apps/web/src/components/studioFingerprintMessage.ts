import { t } from '@lingui/core/macro';

import type { StudioFingerprintQueue } from '../platform/admin/metadataApi';

// The counts a forced fingerprint returns, for a studio's or a performer's scenes.
type FingerprintQueueCounts = Omit<StudioFingerprintQueue, 'studioId'>;

// One sentence per outcome of "Force missing fingerprints", the way the scene
// generation batch reports its requests, so queued work is never called existing and nothing
// is called queued when nothing is.
export const studioFingerprintMessage = (
  result: FingerprintQueueCounts,
  subject: 'studio' | 'performer' = 'studio'
): string => {
  const queued = result.queued;
  const promoted = result.promoted ?? 0;
  const alreadyQueued = result.alreadyQueued ?? 0;
  const running = result.running ?? 0;
  const ready = result.ready ?? 0;
  const damaged = result.damaged ?? 0;
  const failed = Math.max(0, (result.failed ?? 0) - damaged);
  const unavailable = result.unavailable ?? 0;
  const parts: string[] = [];
  if (queued > 0) {
    parts.push(queued === 1 ? t`Queued 1 fingerprint job.` : t`Queued ${queued} fingerprint jobs.`);
  }
  if (promoted > 0) {
    parts.push(
      promoted === 1
        ? t`1 already queued — moved to the front.`
        : t`${promoted} already queued — moved to the front.`
    );
  }
  if (alreadyQueued > 0) {
    parts.push(alreadyQueued === 1 ? t`1 already queued.` : t`${alreadyQueued} already queued.`);
  }
  if (running > 0) {
    parts.push(running === 1 ? t`1 already running.` : t`${running} already running.`);
  }
  if (ready > 0) {
    parts.push(ready === 1 ? t`1 already ready.` : t`${ready} already ready.`);
  }
  if (damaged > 0) {
    parts.push(
      damaged === 1
        ? t`1 can't be fingerprinted (damaged file).`
        : t`${damaged} can't be fingerprinted (damaged files).`
    );
  }
  if (failed > 0) {
    parts.push(
      failed === 1
        ? t`1 failed and isn't retried from here; retry it from its scene.`
        : t`${failed} failed and aren't retried from here; retry them from their scenes.`
    );
  }
  if (unavailable > 0) {
    parts.push(
      unavailable === 1
        ? t`1 has no available file to fingerprint.`
        : t`${unavailable} have no available file to fingerprint.`
    );
  }
  if (parts.length === 0) {
    return subject === 'performer'
      ? t`Every scene with this performer already has a fingerprint.`
      : t`Every scene in this studio already has a fingerprint.`;
  }
  return parts.join(' ');
};
