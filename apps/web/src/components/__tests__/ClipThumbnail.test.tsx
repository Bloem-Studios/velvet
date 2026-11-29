import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import ClipThumbnail from '../ClipThumbnail';
import {
  CLIP_THUMBNAIL_RETRY_DELAYS_MS,
  clipThumbnailUrl,
} from '../../modules/clips/clipThumbnail';

const policy = vi.hoisted(() => ({ imagesAllowed: true }));
vi.mock('../../app/context/ClientPolicyProvider', () => ({
  useClientPolicy: () => policy,
}));

const slot = () => screen.getByTestId('clip-thumbnail');
const image = () => slot().querySelector('img');

describe('clip thumbnails', () => {
  beforeEach(() => {
    policy.imagesAllowed = true;
    vi.useFakeTimers();
  });
  afterEach(() => vi.useRealTimers());

  it('names the scene and the exact moment only', () => {
    expect(clipThumbnailUrl({ sceneId: 'scene-1', startMs: 83_251 })).toBe(
      '/api/v1/scenes/scene-1/clip-thumbnails/83251'
    );
    expect(clipThumbnailUrl({ sceneId: 'a/b', startMs: 4.7 })).toBe(
      '/api/v1/scenes/a%2Fb/clip-thumbnails/4'
    );
    for (const startMs of [-1, -4.7, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(clipThumbnailUrl({ sceneId: 'scene-1', startMs })).toBeNull();
    }
  });

  it('keeps the placeholder and asks for nothing for an invalid start', () => {
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: -500 }} />);
    expect(image()).toBeNull();
    expect(slot().dataset.state).toBe('placeholder');
    expect(slot().className).toMatch(/aspect-video/);
    expect(slot().querySelector('svg')).not.toBeNull();
  });

  it('asks again only once when the browser reports one failure twice', () => {
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    const failed = image()!;
    fireEvent.error(failed);
    fireEvent.error(failed);
    // The first report's retry was replaced, not left to fire as well.
    expect(vi.getTimerCount()).toBe(1);
  });

  it('asks for nothing more once unmounted during the backoff', () => {
    const { unmount } = render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    fireEvent.error(image()!);
    expect(vi.getTimerCount()).toBe(1);
    const errors = vi.spyOn(console, 'error');
    unmount();
    expect(vi.getTimerCount()).toBe(0);
    act(() =>
      vi.advanceTimersByTime(
        CLIP_THUMBNAIL_RETRY_DELAYS_MS.reduce((total, delay) => total + delay, 0)
      )
    );
    expect(document.querySelector('img')).toBeNull();
    expect(errors).not.toHaveBeenCalled();
    errors.mockRestore();
  });

  it('holds a fixed-size placeholder slot and loads the frame lazily', () => {
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    expect(slot().className).toMatch(/aspect-video/);
    expect(slot().getAttribute('aria-hidden')).toBe('true');
    expect(slot().dataset.state).toBe('loading');
    expect(slot().querySelector('svg')).not.toBeNull();
    const img = image()!;
    expect(img.getAttribute('src')).toBe('/api/v1/scenes/scene-1/clip-thumbnails/1500');
    expect(img.getAttribute('loading')).toBe('lazy');
    expect(img.getAttribute('alt')).toBe('');
    expect(img.className).toMatch(/opacity-0/);

    fireEvent.load(img);
    expect(slot().dataset.state).toBe('ready');
    expect(image()!.className).toMatch(/opacity-100/);
    expect(slot().querySelector('svg')).toBeNull();
  });

  it('asks again with backoff while the frame is being made, then keeps the placeholder', () => {
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    for (const delay of CLIP_THUMBNAIL_RETRY_DELAYS_MS) {
      const failed = image()!;
      fireEvent.error(failed);
      act(() => vi.advanceTimersByTime(delay - 1));
      expect(image()).toBe(failed);
      act(() => vi.advanceTimersByTime(1));
      // A new element asks the server again for the same frame.
      expect(image()).not.toBe(failed);
      expect(image()!.getAttribute('src')).toBe('/api/v1/scenes/scene-1/clip-thumbnails/1500');
    }
    fireEvent.error(image()!);
    expect(image()).toBeNull();
    expect(slot().dataset.state).toBe('placeholder');
    expect(slot().querySelector('svg')).not.toBeNull();
  });

  it('shows a frame that becomes ready on a later try', () => {
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    fireEvent.error(image()!);
    act(() => vi.advanceTimersByTime(CLIP_THUMBNAIL_RETRY_DELAYS_MS[0]));
    fireEvent.load(image()!);
    expect(slot().dataset.state).toBe('ready');
  });

  it('starts afresh for another moment', () => {
    const { rerender } = render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    fireEvent.load(image()!);
    rerender(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 2_000 }} />);
    expect(slot().dataset.state).toBe('loading');
    expect(image()!.getAttribute('src')).toBe('/api/v1/scenes/scene-1/clip-thumbnails/2000');
  });

  it('loads nothing when the policy denies images', () => {
    policy.imagesAllowed = false;
    render(<ClipThumbnail clip={{ sceneId: 'scene-1', startMs: 1_500 }} />);
    expect(image()).toBeNull();
    expect(slot().dataset.state).toBe('placeholder');
  });
});
