import { describe, expect, it } from 'vitest';

import { studioFingerprintMessage } from '../studioFingerprintMessage';

const studioId = '00000000-0000-4000-8000-000000000001';

describe('studioFingerprintMessage', () => {
  it('reports queued work moved to the front and a damaged file', () => {
    expect(
      studioFingerprintMessage({
        studioId,
        targetCount: 35,
        queued: 0,
        promoted: 35,
        failed: 1,
        damaged: 1,
      })
    ).toBe("35 already queued — moved to the front. 1 can't be fingerprinted (damaged file).");
  });

  it('says every scene has a fingerprint when nothing is missing, never already queued', () => {
    const message = studioFingerprintMessage({ studioId, targetCount: 0, queued: 0 });
    expect(message).toBe('Every scene in this studio already has a fingerprint.');
    expect(message).not.toContain('queued');
  });

  it('says every scene of a performer has a fingerprint when nothing is missing', () => {
    expect(studioFingerprintMessage({ targetCount: 0, queued: 0 }, 'performer')).toBe(
      'Every scene with this performer already has a fingerprint.'
    );
    expect(studioFingerprintMessage({ targetCount: 2, queued: 1, promoted: 1 }, 'performer')).toBe(
      'Queued 1 fingerprint job. 1 already queued — moved to the front.'
    );
  });

  it('reports each outcome in one sentence, singular and plural', () => {
    expect(
      studioFingerprintMessage({
        studioId,
        targetCount: 4,
        queued: 1,
        promoted: 1,
        alreadyQueued: 1,
        running: 1,
        ready: 1,
        failed: 2,
        damaged: 1,
        unavailable: 1,
      })
    ).toBe(
      'Queued 1 fingerprint job. 1 already queued — moved to the front. 1 already queued. ' +
        "1 already running. 1 already ready. 1 can't be fingerprinted (damaged file). " +
        "1 failed and isn't retried from here; retry it from its scene. " +
        '1 has no available file to fingerprint.'
    );
    expect(
      studioFingerprintMessage({
        studioId,
        targetCount: 12,
        queued: 3,
        promoted: 2,
        alreadyQueued: 4,
        running: 2,
        ready: 2,
        failed: 5,
        damaged: 2,
        unavailable: 2,
      })
    ).toBe(
      'Queued 3 fingerprint jobs. 2 already queued — moved to the front. 4 already queued. ' +
        "2 already running. 2 already ready. 2 can't be fingerprinted (damaged files). " +
        "3 failed and aren't retried from here; retry them from their scenes. " +
        '2 have no available file to fingerprint.'
    );
  });

  it('never calls running or failed work queued when nothing was queued', () => {
    const message = studioFingerprintMessage({
      studioId,
      targetCount: 0,
      queued: 0,
      running: 2,
      failed: 1,
    });
    expect(message).toBe(
      "2 already running. 1 failed and isn't retried from here; retry it from its scene."
    );
    expect(message).not.toContain('queued');
  });
});
