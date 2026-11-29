import React from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import DiscreetModeGuard from '../DiscreetModeGuard';
import { DISCREET_MODE_STORAGE_KEY, readDiscreetMode, setDiscreetMode } from '../discreetMode';
import DiscreetModeSettings from '../../../components/settings/DiscreetModeSettings';

let visibility: DocumentVisibilityState = 'visible';
let focused = true;

const playingVideo = () => {
  const video = document.createElement('video');
  let paused = false;
  Object.defineProperty(video, 'paused', { get: () => paused, configurable: true });
  video.pause = vi.fn(() => {
    paused = true;
  });
  document.body.appendChild(video);
  return video;
};

const hidePage = () => {
  visibility = 'hidden';
  focused = false;
  document.dispatchEvent(new Event('visibilitychange'));
};
const showPage = () => {
  visibility = 'visible';
  focused = true;
  document.dispatchEvent(new Event('visibilitychange'));
};
const cover = () => screen.getByTestId('discreet-cover');

describe('discreet mode', () => {
  beforeEach(() => {
    window.localStorage.clear();
    visibility = 'visible';
    focused = true;
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    });
    vi.spyOn(document, 'hasFocus').mockImplementation(() => focused);
    document.title = 'Velvet Library';
  });
  afterEach(() => {
    cleanup();
    document.querySelectorAll('video').forEach((video) => video.remove());
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it('is off by default and then leaves the page alone', () => {
    expect(readDiscreetMode()).toBe(false);
    const video = playingVideo();
    render(<DiscreetModeGuard />);
    hidePage();
    fireEvent.blur(window);
    expect(screen.queryByTestId('discreet-cover')).toBeNull();
    expect(video.pause).not.toHaveBeenCalled();
    expect(document.title).toBe('Velvet Library');
  });

  it('covers the app and pauses video in the hide event itself, before any render', () => {
    setDiscreetMode(true);
    const video = playingVideo();
    render(<DiscreetModeGuard />);
    expect(cover()).not.toBeVisible();

    // No act(), no await: the cover must be up when the event returns, before the next paint.
    hidePage();
    expect(cover().hidden).toBe(false);
    expect(video.pause).toHaveBeenCalledTimes(1);
    expect(document.title).toBe('Velvet');
    expect(cover()).toHaveTextContent('Velvet');

    showPage();
    expect(cover().hidden).toBe(true);
    // Coming back does not start the video again.
    expect(video.paused).toBe(true);
  });

  it('covers on blur and uncovers on focus', () => {
    setDiscreetMode(true);
    const video = playingVideo();
    render(<DiscreetModeGuard />);
    focused = false;
    fireEvent.blur(window);
    expect(cover().hidden).toBe(false);
    expect(video.pause).toHaveBeenCalledTimes(1);
    focused = true;
    fireEvent.focus(window);
    expect(cover().hidden).toBe(true);
  });

  it('stays covered when focus returns to a page that is still hidden', () => {
    setDiscreetMode(true);
    render(<DiscreetModeGuard />);
    hidePage();
    fireEvent.focus(window);
    expect(cover().hidden).toBe(false);
  });

  it('keeps the title neutral while on and gives the app its title back when turned off', async () => {
    setDiscreetMode(true);
    render(<DiscreetModeGuard />);
    expect(document.title).toBe('Velvet');
    // A page naming a scene while discreet mode is on never reaches the tab.
    document.title = 'Fixture scene 1';
    await waitFor(() => expect(document.title).toBe('Velvet'));

    act(() => setDiscreetMode(false));
    expect(screen.queryByTestId('discreet-cover')).toBeNull();
    expect(document.title).toBe('Fixture scene 1');
  });

  it('saves the setting on this device and follows a change made in another tab', () => {
    const { unmount } = render(<DiscreetModeSettings />);
    const toggle = screen.getByRole('switch', { name: 'Discreet mode' });
    expect(toggle).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByText(/Browsers can't block screenshots/)).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-checked', 'true');
    expect(window.localStorage.getItem(DISCREET_MODE_STORAGE_KEY)).toBe('on');
    unmount();

    render(<DiscreetModeSettings />);
    expect(screen.getByRole('switch', { name: 'Discreet mode' })).toHaveAttribute(
      'aria-checked',
      'true'
    );

    act(() => {
      window.localStorage.removeItem(DISCREET_MODE_STORAGE_KEY);
      window.dispatchEvent(new StorageEvent('storage', { key: DISCREET_MODE_STORAGE_KEY }));
    });
    expect(screen.getByRole('switch', { name: 'Discreet mode' })).toHaveAttribute(
      'aria-checked',
      'false'
    );
  });
});
