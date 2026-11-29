import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createScrubberPriorityQueue,
  SCRUBBER_PRIORITY_BATCH,
  SCRUBBER_PRIORITY_DEBOUNCE_MS,
  SCRUBBER_PRIORITY_INTERVAL_MS,
  IMAGES_DISABLED_BY_POLICY,
} from '../scrubberPriorityQueue';

const scene = (index: number) => `00000000-0000-4000-8000-${String(index).padStart(12, '0')}`;

describe('scrubber priority queue', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('batches the scenes that scroll in together and asks for each once', async () => {
    const send = vi.fn().mockResolvedValue({ prioritized: 2 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('library', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS / 2);
    queue.request('library', scene(2));
    queue.request('library', scene(1));
    expect(send).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    expect(send).toHaveBeenCalledTimes(1);
    expect(send).toHaveBeenCalledWith('library', [scene(1), scene(2)]);
    // Already asked: a card that scrolls back into view asks nothing more.
    queue.request('library', scene(2));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 3);
    expect(send).toHaveBeenCalledTimes(1);
  });

  it('bounds each request and spaces them out, one at a time', async () => {
    let resolve: () => void = () => undefined;
    const send = vi.fn(() => new Promise<void>((done) => (resolve = done)));
    const queue = createScrubberPriorityQueue({ send });
    for (let index = 0; index < SCRUBBER_PRIORITY_BATCH + 2; index += 1)
      queue.request('library', scene(index));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0][1]).toHaveLength(SCRUBBER_PRIORITY_BATCH);
    // Nothing more while the first is in flight, however long it takes.
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 2);
    expect(send).toHaveBeenCalledTimes(1);
    resolve();
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS - 1);
    expect(send).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(send).toHaveBeenCalledTimes(2);
    expect(send.mock.calls[1]).toEqual(['library', [scene(48), scene(49)]]);
  });

  it('keeps libraries apart', async () => {
    const send = vi.fn().mockResolvedValue({ prioritized: 1 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('first', scene(1));
    queue.request('second', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS);
    expect(send.mock.calls).toEqual([
      ['first', [scene(1)]],
      ['second', [scene(1)]],
    ]);
  });

  it('waits out a rate limit and asks again for what it was refused', async () => {
    const send = vi
      .fn()
      .mockRejectedValueOnce(
        Object.assign(new Error('limited'), { status: 429, retryAfterMs: 20_000 })
      )
      .mockResolvedValue({ prioritized: 1 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('library', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    queue.request('library', scene(2));
    await vi.advanceTimersByTimeAsync(19_999);
    expect(send).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(send).toHaveBeenCalledTimes(2);
    expect(send.mock.calls[1]).toEqual(['library', [scene(1), scene(2)]]);
  });

  it('drops a failed batch and keeps asking, including after an unreadable policy', async () => {
    const send = vi
      .fn()
      .mockRejectedValueOnce(Object.assign(new Error('unavailable'), { status: 503 }))
      .mockRejectedValueOnce(
        Object.assign(new Error('policy'), { status: 403, code: 'client_policy_unavailable' })
      )
      .mockResolvedValue({ prioritized: 1 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('library', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    queue.request('library', scene(2));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS);
    queue.request('library', scene(3));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 2);
    expect(send.mock.calls).toEqual([
      ['library', [scene(1)]],
      ['library', [scene(2)]],
      ['library', [scene(3)]],
    ]);
  });

  it('stops asking only for the library whose image rule denies this client', async () => {
    const send = vi
      .fn()
      .mockRejectedValueOnce(
        Object.assign(new Error('denied'), { status: 403, code: IMAGES_DISABLED_BY_POLICY })
      )
      .mockResolvedValue({ prioritized: 1 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('denied', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    queue.request('denied', scene(2));
    queue.request('allowed', scene(3));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 2);
    expect(send.mock.calls).toEqual([
      ['denied', [scene(1)]],
      ['allowed', [scene(3)]],
    ]);
    // A new account starts afresh: the library may be asked about again.
    queue.reset();
    queue.request('denied', scene(4));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    expect(send).toHaveBeenLastCalledWith('denied', [scene(4)]);
  });

  it('sends a tentative ask once without using up the scene\'s ask', async () => {
    const send = vi.fn().mockResolvedValue({ prioritized: 0 });
    const queue = createScrubberPriorityQueue({ send });
    queue.request('library', scene(1), { tentative: true });
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_DEBOUNCE_MS);
    queue.request('library', scene(1), { tentative: true });
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 2);
    expect(send).toHaveBeenCalledTimes(1);
    // The work was not queued yet; once a card sees it waiting, it still asks.
    queue.request('library', scene(1));
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS);
    expect(send).toHaveBeenCalledTimes(2);
    queue.request('library', scene(1));
    queue.request('library', scene(1), { tentative: true });
    await vi.advanceTimersByTimeAsync(SCRUBBER_PRIORITY_INTERVAL_MS * 2);
    expect(send).toHaveBeenCalledTimes(2);
  });
});
