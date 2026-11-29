import React from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import VidstackVideoPlayer from '../VidstackVideoPlayer';

// The player-level error Vidstack notifies for a fatal hls.js error (HLSProvider #onFatalError:
// notify('error', { message, code: 1, error })). hls.js gives up on a 409 at once and never sets
// video.error, so this is all Chromium reports when a session ends mid-stream.
type PlayerError = (detail: {
  message: string;
  code?: number;
  error?: Error;
  mediaError?: MediaError;
}) => void;
const player: { onError?: PlayerError } = {};

vi.mock('@vidstack/react', () => ({
  MediaPlayer: ({
    children,
    onError,
  }: React.PropsWithChildren<{ onError?: PlayerError } & Record<string, unknown>>) => {
    player.onError = onError;
    return (
      <div data-testid="mock-media-player" data-media-player="">
        {children}
      </div>
    );
  },
  SeekButton: ({ seconds, ...props }: React.PropsWithChildren<{ seconds: number }>) => (
    <button data-seconds={seconds} {...props} />
  ),
  Poster: () => <div data-testid="mock-poster" />,
  MediaProvider: ({ children }: React.PropsWithChildren) => (
    <div>
      {children}
      <video data-testid="mock-media-provider" />
    </div>
  ),
  Track: () => null,
  isHLSProvider: () => false,
}));

vi.mock('@vidstack/react/player/layouts/default', () => ({
  DefaultVideoLayout: () => <div data-testid="mock-default-video-layout" />,
  DefaultMenuItem: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  defaultLayoutIcons: {},
}));

const master = '/api/v1/playback-sessions/session-1/master.m3u8';

const playingVideo = () => {
  const video = screen.getByTestId('mock-media-provider') as HTMLVideoElement;
  Object.defineProperty(video, 'duration', { value: 600, configurable: true });
  Object.defineProperty(video, 'paused', { value: false, configurable: true });
  video.load = vi.fn();
  video.play = vi.fn().mockResolvedValue(undefined);
  fireEvent(video, new Event('loadedmetadata'));
  return video;
};

const hlsFatal409 = () =>
  player.onError?.({
    message: 'HTTP Error 409 Conflict',
    code: 1,
    error: new Error('HTTP Error 409 Conflict'),
  });

describe('VidstackVideoPlayer after a mid-stream GPU stall', () => {
  beforeEach(() => {
    player.onError = undefined;
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')));
    Object.defineProperty(HTMLMediaElement.prototype, 'play', {
      configurable: true,
      value: vi.fn().mockResolvedValue(undefined),
    });
    Object.defineProperty(HTMLMediaElement.prototype, 'load', {
      configurable: true,
      value: vi.fn(),
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('asks for a replacement session when hls.js reports a fatal 409 (Chromium)', async () => {
    const onSourceFailure = vi.fn().mockResolvedValue(true);
    render(<VidstackVideoPlayer src={master} autoPlay onSourceFailure={onSourceFailure} />);
    const video = playingVideo();

    act(() => hlsFatal409());

    await waitFor(() => expect(onSourceFailure).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('video-recovery-status')).toBeTruthy();
    expect(screen.queryByText('Playback interrupted')).toBeNull();
    expect(video.load).not.toHaveBeenCalled();
  });

  it('shows the failure when a fatal provider error is not a restart', async () => {
    const onSourceFailure = vi.fn().mockResolvedValue(false);
    render(<VidstackVideoPlayer src={master} autoPlay onSourceFailure={onSourceFailure} />);
    playingVideo();

    act(() => hlsFatal409());

    expect(await screen.findByText('Playback interrupted')).toBeTruthy();
    expect(onSourceFailure).toHaveBeenCalledTimes(1);
  });

  it('never reloads the dead session on native HLS while the replacement is decided (Safari)', async () => {
    let answer: (replacing: boolean) => void = () => undefined;
    const onSourceFailure = vi.fn(
      () =>
        new Promise<boolean>((resolve) => {
          answer = resolve;
        })
    );
    render(<VidstackVideoPlayer src={master} autoPlay onSourceFailure={onSourceFailure} />);
    const video = playingVideo();

    fireEvent(video, new Event('error'));
    fireEvent(video, new Event('error'));
    expect(onSourceFailure).toHaveBeenCalledTimes(1);
    await act(async () => {
      answer(true);
      await Promise.resolve();
    });
    expect(video.load).not.toHaveBeenCalled();
  });
});
