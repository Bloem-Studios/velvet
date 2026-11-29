import { afterEach, describe, expect, it } from 'vitest';

import {
  forgetVRLayoutRecheck,
  markVRLayoutRecheck,
  resetVRLayoutRechecks,
  vrLayoutRecheckCount,
  vrLayoutRecheckInterval,
  vrLayoutRecheckIntervalMs,
} from '../vrLayoutRecheck';

describe('VR layout recheck after a tag edit', () => {
  afterEach(() => resetVRLayoutRechecks());

  it('re-reads only the edited scene, and only for a short while', () => {
    markVRLayoutRecheck('scene-a', 1_000);
    expect(vrLayoutRecheckInterval('scene-a', 2_000)).toBe(vrLayoutRecheckIntervalMs);
    expect(vrLayoutRecheckInterval('scene-b', 2_000)).toBe(false);
    expect(vrLayoutRecheckInterval('scene-a', 16_000)).toBe(false);
    expect(vrLayoutRecheckInterval('scene-a', 2_000)).toBe(false);
  });

  it('drops passed windows of every scene on any read', () => {
    markVRLayoutRecheck('left-behind', 1_000);
    markVRLayoutRecheck('current', 10_000);
    expect(vrLayoutRecheckCount()).toBe(2);
    expect(vrLayoutRecheckInterval('current', 17_000)).toBe(vrLayoutRecheckIntervalMs);
    expect(vrLayoutRecheckCount()).toBe(1);
  });

  it('drops a scene whose page went away once its window passed, and keeps a running one', () => {
    markVRLayoutRecheck('scene-a', 1_000);
    forgetVRLayoutRecheck('scene-a', 2_000);
    expect(vrLayoutRecheckCount()).toBe(1);
    forgetVRLayoutRecheck('scene-a', 16_000);
    expect(vrLayoutRecheckCount()).toBe(0);
  });
});
