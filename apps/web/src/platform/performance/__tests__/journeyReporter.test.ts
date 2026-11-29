import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createJourneyReporter, type JourneySender } from '../journeyReporter';
import type { JourneySample } from '../journeys';

const sample = (durationMs: number): JourneySample => ({
  journey: 'browse_page',
  platform: 'web',
  build: 'test',
  durationMs,
});

const setVisibility = (state: DocumentVisibilityState) => {
  Object.defineProperty(document, 'visibilityState', { value: state, configurable: true });
  document.dispatchEvent(new Event('visibilitychange'));
};

describe('journey reporter', () => {
  let send: ReturnType<typeof vi.fn<JourneySender>>;
  let reporter: ReturnType<typeof createJourneyReporter>;

  beforeEach(() => {
    vi.useFakeTimers();
    send = vi.fn<JourneySender>(async () => 'sent');
    reporter = createJourneyReporter({ send, target: window, document });
  });

  afterEach(() => {
    reporter.stop();
    setVisibility('visible');
    vi.useRealTimers();
  });

  it('batches samples and flushes them every 30 seconds', async () => {
    reporter.record(sample(1));
    reporter.record(sample(2));
    await vi.advanceTimersByTimeAsync(29_999);
    expect(send).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(1);
    expect(send).toHaveBeenCalledTimes(1);
    expect(send).toHaveBeenCalledWith([sample(1), sample(2)], { keepalive: false });

    await vi.advanceTimersByTimeAsync(30_000);
    expect(send).toHaveBeenCalledTimes(1);
  });

  it('sends a full batch of 50 immediately and never more than 50 per request', async () => {
    for (let i = 0; i < 50; i += 1) reporter.record(sample(i));
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0][0]).toHaveLength(50);

    for (let i = 50; i < 101; i += 1) reporter.record(sample(i));
    await vi.advanceTimersByTimeAsync(0);
    await reporter.flush();
    expect(send.mock.calls.map(([batch]) => batch.length)).toEqual([50, 50, 1]);
  });

  it('flushes with keepalive when the page is hidden or unloaded', async () => {
    reporter.record(sample(1));
    setVisibility('hidden');
    await vi.advanceTimersByTimeAsync(0);
    expect(send).toHaveBeenLastCalledWith([sample(1)], { keepalive: true });

    reporter.record(sample(2));
    window.dispatchEvent(new Event('pagehide'));
    await vi.advanceTimersByTimeAsync(0);
    expect(send).toHaveBeenLastCalledWith([sample(2)], { keepalive: true });
  });

  it('stops sending for the session once the server reports collection disabled', async () => {
    send.mockResolvedValueOnce('disabled');
    reporter.record(sample(1));
    await reporter.flush();
    reporter.record(sample(2));
    await reporter.flush();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(send).toHaveBeenCalledTimes(1);
    expect(reporter.isDisabled()).toBe(true);
  });

  it('drops a failed batch instead of retrying forever', async () => {
    send.mockResolvedValueOnce('failed');
    reporter.record(sample(1));
    await reporter.flush();
    await reporter.flush();
    expect(send).toHaveBeenCalledTimes(1);
  });

  it('does not call the sender when there is nothing to send', async () => {
    await reporter.flush();
    setVisibility('hidden');
    await vi.advanceTimersByTimeAsync(30_000);
    expect(send).not.toHaveBeenCalled();
  });
});
