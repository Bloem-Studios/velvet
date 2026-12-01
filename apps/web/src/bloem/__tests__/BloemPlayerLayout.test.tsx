import React from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import VidstackVideoPlayer from '../../components/VidstackVideoPlayer';

// Vidstack's slider previews request a placement frame when they connect or resize. Unpatched,
// a frame that runs after the slider is destroyed reads its cleared props and throws;
// patches/@vidstack+react+1.15.7.patch drops such a frame, and the last test below proves it.
// Each test still lets the frames the player requests run while it is mounted, so teardown
// never races jsdom's frame timer.
const requestFrame = window.requestAnimationFrame.bind(window);
const cancelFrame = window.cancelAnimationFrame.bind(window);
const pendingFrames = new Set<number>();
let runningFrame: FrameRequestCallback | null = null;
const nextFrame = () => new Promise<void>((resolve) => requestFrame(() => resolve()));

beforeEach(() => {
  pendingFrames.clear();
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    const id = requestFrame((time) => {
      pendingFrames.delete(id);
      runningFrame = callback;
      try {
        callback(time);
      } finally {
        runningFrame = null;
      }
    });
    // A callback that requests itself again is a frame loop (Vidstack keeps one for its jobs);
    // it never finishes, so it is not work to wait for.
    if (callback !== runningFrame) pendingFrames.add(id);
    return id;
  });
  vi.stubGlobal('cancelAnimationFrame', (id: number) => {
    pendingFrames.delete(id);
    cancelFrame(id);
  });
});

afterEach(async () => {
  try {
    for (let frames = 0; pendingFrames.size > 0; frames += 1) {
      if (frames === 10) throw new Error('The player kept requesting animation frames.');
      await act(nextFrame);
    }
    await act(async () => cleanup());
  } finally {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

const stubPlayerEnvironment = () => {
  vi.stubGlobal('PointerEvent', MouseEvent);
  vi.stubGlobal(
    'VTTCue',
    class {
      constructor(
        public startTime: number,
        public endTime: number,
        public text: string
      ) {}
    }
  );
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => undefined);
  vi.stubGlobal('matchMedia', (media: string) => ({
    media,
    matches: false,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
  }));
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  );
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  );
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue();
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => undefined);
};


const renderPlayer = async () => {
  stubPlayerEnvironment();
  const { container } = render(
    <VidstackVideoPlayer src="/fixture.mp4" duration={100} autoPlay={false} load="eager" title="A scene" />
  );
  const video = await waitFor(() => {
    const found = container.querySelector('video');
    expect(found).not.toBeNull();
    return found!;
  });
  Object.defineProperties(video, {
    duration: { configurable: true, value: 100 },
    readyState: { configurable: true, value: 4 },
    currentTime: { configurable: true, writable: true, value: 20 },
    seekable: { configurable: true, value: { length: 1, start: () => 0, end: () => 100 } },
  });
  await waitFor(() => expect(video.getAttribute('src')).toContain('/fixture.mp4'));
  await act(async () => {
    fireEvent.loadStart(video);
    fireEvent.loadedMetadata(video);
    fireEvent.canPlay(video);
    fireEvent.timeUpdate(video);
  });
  return { container, video };
};

// Bloem: the Silo-style controls replace Vidstack's default layout.
it('shows the Silo-style controls: play disc, skip discs, seek bar, title and time', async () => {
  const { container } = await renderPlayer();
  expect(container.querySelector('.bloem-player')).not.toBeNull();
  expect(container.querySelector('.vds-video-layout')).toBeNull();
  expect(await screen.findByRole('button', { name: 'Play' })).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Back 10 seconds' })).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Forward 30 seconds' })).toBeInTheDocument();
  expect(screen.getByRole('slider', { name: 'Seek' })).toBeInTheDocument();
  expect(screen.getByText('A scene')).toBeInTheDocument();
});

it('opens one settings menu with speed and the A-B loop', async () => {
  await renderPlayer();
  fireEvent.click(await screen.findByRole('button', { name: 'Settings' }));
  const menu = await screen.findByRole('dialog', { name: 'Settings' });
  expect(menu).toHaveTextContent('Speed');
  fireEvent.click(screen.getByRole('button', { name: /A-B loop/ }));
  expect(await screen.findByRole('button', { name: 'Set loop start' })).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  fireEvent.click(screen.getByRole('button', { name: /Speed/ }));
  expect(await screen.findByRole('radio', { name: 'Normal' })).toHaveAttribute('aria-checked', 'true');
});
