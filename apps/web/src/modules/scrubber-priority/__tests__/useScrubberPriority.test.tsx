import React from 'react';
import { act, cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  hoverPreviewAssetWaiting,
  resetScrubberPriorityForTests,
  SCRUBBER_PRIORITY_VISIBLE_MS,
  previewWaiting,
  scrubberWaiting,
  stereoPreviewMayWait,
  useScrubberPriorityOnOpen,
  useScrubberPriorityOnView,
} from '../useScrubberPriority';
import { SCRUBBER_PRIORITY_DEBOUNCE_MS } from '../scrubberPriorityQueue';
import { requestSceneScrubberPriority } from '../../../platform/velvet/scrubberPrioritySdk';

vi.mock('../../../platform/velvet/scrubberPrioritySdk', () => ({
  requestSceneScrubberPriority: vi.fn().mockResolvedValue({ prioritized: 1 }),
}));

type Callback = (entries: Partial<IntersectionObserverEntry>[]) => void;
let observers: { callback: Callback; observed: Set<Element> }[] = [];

class FakeIntersectionObserver {
  private readonly record: { callback: Callback; observed: Set<Element> };
  constructor(callback: Callback) {
    this.record = { callback, observed: new Set() };
    observers.push(this.record);
  }
  observe(element: Element) {
    this.record.observed.add(element);
  }
  unobserve(element: Element) {
    this.record.observed.delete(element);
  }
  disconnect() {
    this.record.observed.clear();
  }
  takeRecords() {
    return [];
  }
}

const observed = () => observers.flatMap((observer) => [...observer.observed]);
const show = (element: Element, ratio = 1) =>
  act(() =>
    observers.forEach((observer) =>
      observer.callback([{ target: element, isIntersecting: ratio > 0, intersectionRatio: ratio }])
    )
  );

const Card = ({ id, enabled }: { id: string; enabled: boolean }) => {
  const ref = useScrubberPriorityOnView<HTMLDivElement>('library', id, enabled);
  return <div ref={ref} data-testid={id} />;
};

const Opened = ({ id, enabled }: { id: string; enabled: boolean }) => {
  useScrubberPriorityOnOpen('library', id, enabled);
  return null;
};

describe('scrubber priority on view', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    observers = [];
    vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver);
  });
  afterEach(() => {
    cleanup();
    resetScrubberPriorityForTests();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it('asks for cards that stay on screen, in one batch', async () => {
    const { getByTestId } = render(
      <>
        <Card id="scene-1" enabled />
        <Card id="scene-2" enabled />
        <Card id="scene-3" enabled />
      </>
    );
    show(getByTestId('scene-1'));
    show(getByTestId('scene-2'), 0.6);
    // Half on screen is the bar; a sliver is not.
    show(getByTestId('scene-3'), 0.2);
    await act(() => vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_VISIBLE_MS));
    expect(requestSceneScrubberPriority).not.toHaveBeenCalled();
    await act(() => vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS));
    expect(requestSceneScrubberPriority).toHaveBeenCalledTimes(1);
    expect(requestSceneScrubberPriority).toHaveBeenCalledWith(
      'library',
      ['scene-1', 'scene-2'],
      expect.any(AbortSignal)
    );
    // An asked card is no longer watched.
    expect(observed()).toEqual([getByTestId('scene-3')]);
  });

  it('ignores a card scrolled past before it settles', async () => {
    const { getByTestId } = render(<Card id="scene-1" enabled />);
    show(getByTestId('scene-1'));
    await act(() => vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_VISIBLE_MS / 2));
    show(getByTestId('scene-1'), 0);
    await act(() => vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_VISIBLE_MS * 10));
    expect(requestSceneScrubberPriority).not.toHaveBeenCalled();
  });

  it('watches nothing for a card that may not show a scrubber or under a data saver', () => {
    render(<Card id="scene-1" enabled={false} />);
    expect(observed()).toEqual([]);
    cleanup();
    Object.defineProperty(navigator, 'connection', {
      value: { saveData: true },
      configurable: true,
    });
    try {
      render(<Card id="scene-2" enabled />);
      expect(observed()).toEqual([]);
    } finally {
      delete (navigator as Navigator & { connection?: unknown }).connection;
    }
  });

  it('asks for an opened scene once', async () => {
    const { rerender } = render(<Opened id="scene-1" enabled />);
    rerender(<Opened id="scene-1" enabled />);
    render(<Opened id="scene-2" enabled={false} />);
    await act(() => vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS));
    expect(requestSceneScrubberPriority).toHaveBeenCalledTimes(1);
    expect(requestSceneScrubberPriority).toHaveBeenCalledWith(
      'library',
      ['scene-1'],
      expect.any(AbortSignal)
    );
  });

  it('asks only while a scrubber may still come', () => {
    expect(['missing', 'pending', 'stale'].every(scrubberWaiting)).toBe(true);
    expect(['ready', 'failed', 'running'].some(scrubberWaiting)).toBe(false);
  });

  it('asks for a hover preview only while Core says one may still come', () => {
    expect(['missing', 'pending', 'stale'].every(previewWaiting)).toBe(true);
    expect([undefined, 'ready', 'failed', 'running'].some(previewWaiting)).toBe(false);
  });

  it('asks for an opened stereo scene, whose VR hover preview state the page is not told', () => {
    expect(stereoPreviewMayWait([{ stereoLayout: 'mono' }, { stereoLayout: 'side_by_side' }])).toBe(
      true
    );
    expect(stereoPreviewMayWait([{ stereoLayout: 'top_bottom' }])).toBe(true);
    expect(stereoPreviewMayWait([{ stereoLayout: 'mono' }, { stereoLayout: '' }])).toBe(false);
    expect(stereoPreviewMayWait(undefined)).toBe(false);
  });

  it('asks for an opened scene whose flat or VR hover preview is waiting', () => {
    expect(
      hoverPreviewAssetWaiting([
        { type: 'preview', status: 'ready' },
        { type: 'preview_stereo', status: 'pending' },
      ])
    ).toBe(true);
    expect(hoverPreviewAssetWaiting([{ type: 'preview', status: 'stale' }])).toBe(true);
    expect(
      hoverPreviewAssetWaiting([
        { type: 'preview', status: 'ready' },
        { type: 'preview_stereo', status: 'failed' },
        { type: 'sprite', status: 'pending' },
      ])
    ).toBe(false);
    expect(hoverPreviewAssetWaiting(undefined)).toBe(false);
  });
});
