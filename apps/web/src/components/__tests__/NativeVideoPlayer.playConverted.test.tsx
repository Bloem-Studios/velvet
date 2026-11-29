import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import NativeVideoPlayer from '../NativeVideoPlayer';

const mocks = vi.hoisted(() => ({
  report: vi.fn(),
  noFrameSignal: undefined as undefined | (() => void),
}));

vi.mock('../../hooks/useCanonicalPlaybackSource', () => ({
  useCanonicalPlaybackSource: () => ({
    plan: null,
    source: '/api/v1/playback-sessions/session/master.m3u8',
    failed: false,
    retry: vi.fn(),
    watchDirectPlay: true,
    offerColorFix: false,
    reportDirectPlayFailure: mocks.report,
  }),
}));

vi.mock('../../hooks/useDirectPlayWatchdog', () => ({
  useDirectPlayWatchdog: (_video: unknown, options: { onNoFrameSignal?: () => void }) => {
    mocks.noFrameSignal = options.onNoFrameSignal;
  },
}));

describe('NativeVideoPlayer manual Play converted', () => {
  beforeEach(() => {
    mocks.report.mockReset();
    mocks.noFrameSignal = undefined;
  });

  it('offers "Play converted" once the watchdog cannot judge the picture', () => {
    render(<NativeVideoPlayer sceneId="scene" />);
    expect(screen.queryByRole('button', { name: 'Not playing well? Play converted' })).toBeNull();
    act(() => mocks.noFrameSignal?.());
    fireEvent.click(screen.getByRole('button', { name: 'Not playing well? Play converted' }));
    expect(mocks.report).toHaveBeenCalledWith('stalled_unverified');
  });
});
