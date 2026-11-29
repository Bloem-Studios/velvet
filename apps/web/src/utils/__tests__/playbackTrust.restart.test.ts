import { describe, expect, it, vi } from 'vitest';

import { createPlaybackTrustRuntime } from '../playbackTrust';

const mediaWithDuration = (initial: number) => {
  const media = document.createElement('video');
  let duration = initial;
  let currentTime = 0;
  Object.defineProperty(media, 'duration', { get: () => duration });
  Object.defineProperty(media, 'currentTime', {
    get: () => currentTime,
    set: (value: number) => {
      currentTime = value;
    },
  });
  Object.defineProperty(media, 'paused', { get: () => true, configurable: true });
  return {
    media,
    grow: (next: number) => {
      duration = next;
      media.dispatchEvent(new Event('durationchange'));
    },
  };
};

describe('playback trust after a session restart', () => {
  it('keeps the resume position when a new EVENT playlist is still shorter than it', () => {
    const runtime = createPlaybackTrustRuntime({});
    const { media, grow } = mediaWithDuration(4);
    const requestPlay = vi.fn();
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/replacement/master.m3u8',
      initialPosition: 120,
      autoPlay: true,
      duration: 600,
      requestPlay,
      reload: vi.fn(),
      onRecoveryChange: vi.fn(),
    });
    try {
      media.dispatchEvent(new Event('loadedmetadata'));
      media.dispatchEvent(new Event('canplay'));
      // 120 s of a 600 s movie is not a tail position, and the 4 s published so far cannot
      // reach it yet: neither reset to 0 nor play from the start.
      expect(media.currentTime).toBe(0);
      expect(requestPlay).not.toHaveBeenCalled();

      grow(60);
      expect(media.currentTime).toBe(0);
      expect(requestPlay).not.toHaveBeenCalled();

      grow(130);
      expect(media.currentTime).toBe(120);
      expect(requestPlay).toHaveBeenCalled();
    } finally {
      detach();
    }
  });

  it('does not start playing from 0 while metadata for a resume target is delayed', async () => {
    vi.useFakeTimers();
    const runtime = createPlaybackTrustRuntime({});
    // An offset session's playlist is on scene time: it is as long as the movie.
    const { media } = mediaWithDuration(3600);
    Object.defineProperty(media, 'readyState', { get: () => 0, configurable: true });
    const positionsAtPlay: number[] = [];
    const requestPlay = vi.fn(() => {
      positionsAtPlay.push(media.currentTime);
    });
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/restart/master.m3u8',
      initialPosition: 1800,
      autoPlay: true,
      duration: 3600,
      requestPlay,
      reload: vi.fn(),
      onRecoveryChange: vi.fn(),
    });
    try {
      await vi.advanceTimersByTimeAsync(40);
      expect(requestPlay).not.toHaveBeenCalled();
      media.dispatchEvent(new Event('loadedmetadata'));
      expect(media.currentTime).toBe(1800);
      expect(positionsAtPlay[0]).toBe(1800);
    } finally {
      detach();
      vi.useRealTimers();
    }
  });

  it('holds recovery of a dead session while the player asks whether it must restart', async () => {
    const runtime = createPlaybackTrustRuntime({});
    const media = document.createElement('video');
    Object.defineProperty(media, 'duration', { get: () => 600 });
    Object.defineProperty(media, 'paused', { get: () => false, configurable: true });
    const reload = vi.fn();
    let answer: (restarting: boolean) => void = () => undefined;
    const interceptError = vi.fn(
      () =>
        new Promise<boolean>((resolve) => {
          answer = resolve;
        })
    );
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/dead/master.m3u8',
      autoPlay: true,
      duration: 600,
      requestPlay: vi.fn(),
      reload,
      interceptError,
      onRecoveryChange: vi.fn(),
    });
    try {
      media.dispatchEvent(new Event('loadedmetadata'));
      media.dispatchEvent(new Event('error'));
      media.dispatchEvent(new Event('error'));
      expect(interceptError).toHaveBeenCalledTimes(1);
      expect(reload).not.toHaveBeenCalled();
      answer(true);
      await Promise.resolve();
      await Promise.resolve();
      expect(reload).not.toHaveBeenCalled();
    } finally {
      detach();
    }
  });

  it('recovers as before when the session does not need a restart', async () => {
    const runtime = createPlaybackTrustRuntime({});
    const media = document.createElement('video');
    Object.defineProperty(media, 'duration', { get: () => 600 });
    Object.defineProperty(media, 'paused', { get: () => false, configurable: true });
    const reload = vi.fn();
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/alive/master.m3u8',
      autoPlay: true,
      duration: 600,
      requestPlay: vi.fn(),
      reload,
      interceptError: () => Promise.resolve(false),
      onRecoveryChange: vi.fn(),
    });
    try {
      media.dispatchEvent(new Event('loadedmetadata'));
      media.dispatchEvent(new Event('error'));
      await Promise.resolve();
      await Promise.resolve();
      expect(reload).toHaveBeenCalledTimes(1);
    } finally {
      detach();
    }
  });

  // A session started at the target serves it in its first segment: the target is never refused
  // or reset, whatever the element reports as its duration so far.
  it.each([
    ['an EVENT playlist (live duration)', Number.POSITIVE_INFINITY],
    ['a playlist that has just ended two seconds after the target', 1802],
  ])('places a target at the stream start at once on %s', (_name, reported) => {
    const runtime = createPlaybackTrustRuntime({});
    const { media } = mediaWithDuration(reported);
    const requestPlay = vi.fn();
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/offset/master.m3u8',
      initialPosition: 1801,
      streamStart: 1800,
      autoPlay: true,
      requestPlay,
      reload: vi.fn(),
      onRecoveryChange: vi.fn(),
    });
    try {
      media.dispatchEvent(new Event('loadedmetadata'));
      expect(media.currentTime).toBe(1801);
      expect(requestPlay).toHaveBeenCalled();
    } finally {
      detach();
    }
  });

  it('never resets an offset stream to 0, before its start', () => {
    const runtime = createPlaybackTrustRuntime({});
    const { media } = mediaWithDuration(1802);
    media.currentTime = 1800;
    const detach = runtime.attachMedia(media, {
      source: '/api/v1/playback-sessions/offset/master.m3u8',
      streamStart: 1800,
      autoPlay: true,
      requestPlay: vi.fn(),
      reload: vi.fn(),
      onRecoveryChange: vi.fn(),
    });
    try {
      media.dispatchEvent(new Event('loadedmetadata'));
      expect(media.currentTime).toBe(1800);
    } finally {
      detach();
    }
  });
});
