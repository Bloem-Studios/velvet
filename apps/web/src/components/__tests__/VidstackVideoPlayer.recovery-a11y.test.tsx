import React from 'react';
import { i18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import VidstackVideoPlayer from '../VidstackVideoPlayer';

vi.mock('@vidstack/react', () => ({
  MediaPlayer: ({ children }: React.PropsWithChildren<Record<string, unknown>>) => (
    <div data-testid="mock-media-player" data-media-player="">
      {children}
    </div>
  ),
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

const playingVideo = () => {
  const video = screen.getByTestId('mock-media-provider') as HTMLVideoElement;
  Object.defineProperty(video, 'duration', { value: 600, configurable: true });
  Object.defineProperty(video, 'paused', { value: false, configurable: true });
  video.load = vi.fn();
  video.play = vi.fn().mockResolvedValue(undefined);
  fireEvent(video, new Event('loadedmetadata'));
  return video;
};

describe('VidstackVideoPlayer recovery announcements', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')));
    Object.defineProperty(HTMLMediaElement.prototype, 'play', {
      configurable: true,
      value: vi.fn().mockResolvedValue(undefined),
    });
    Object.defineProperty(HTMLMediaElement.prototype, 'load', { configurable: true, value: vi.fn() });
  });

  afterEach(() => {
    i18n.activate('en');
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('announces a reconnect once per episode, not on every time update', () => {
    render(<VidstackVideoPlayer src="/video.mp4" autoPlay />);
    const video = playingVideo();
    const announcer = screen.getByTestId('video-recovery-announcement');
    expect(announcer.getAttribute('role')).toBe('status');
    expect(announcer.textContent).toBe('');

    fireEvent(video, new Event('error'));

    expect(screen.getByTestId('video-recovery-status')).toBeTruthy();
    expect(announcer.textContent).toBe('Reconnecting stream…');
    expect(screen.getByTestId('video-recovery-status').getAttribute('role')).toBeNull();

    const mutations: MutationRecord[] = [];
    const observer = new MutationObserver((records) => mutations.push(...records));
    observer.observe(announcer, { childList: true, characterData: true, subtree: true });
    for (let i = 0; i < 10; i += 1) fireEvent(video, new Event('timeupdate'));
    fireEvent(video, new Event('waiting'));
    fireEvent(video, new Event('stalled'));
    mutations.push(...observer.takeRecords());
    observer.disconnect();

    expect(mutations).toHaveLength(0);
  });

  it('localizes the interrupted-playback copy and keeps a keyboard-visible retry', () => {
    i18n.load('xx', {
      [generateMessageId('Playback interrupted')]: 'Wiedergabe unterbrochen',
      [generateMessageId('The connection dropped while streaming. Try reconnecting the stream.')]:
        'Die Verbindung wurde unterbrochen.',
      [generateMessageId('Try Again')]: 'Erneut versuchen',
    });
    i18n.activate('xx');
    render(<VidstackVideoPlayer src="/video.mp4" autoPlay />);
    const video = playingVideo();

    fireEvent(video, new Event('error'));
    fireEvent(video, new Event('error'));

    expect(screen.getByText('Wiedergabe unterbrochen')).toBeTruthy();
    expect(screen.getByText('Die Verbindung wurde unterbrochen.')).toBeTruthy();
    const retry = screen.getByRole('button', { name: 'Erneut versuchen' });
    expect(retry.className).toContain('focus-visible:ring-2');
    retry.focus();
    expect(document.activeElement).toBe(retry);
    const loadsBefore = (video.load as ReturnType<typeof vi.fn>).mock.calls.length;
    fireEvent.click(retry);
    expect((video.load as ReturnType<typeof vi.fn>).mock.calls.length).toBeGreaterThan(loadsBefore);
  });
});
