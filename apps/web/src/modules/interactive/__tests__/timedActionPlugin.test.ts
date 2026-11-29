import { describe, expect, it, vi } from 'vitest';

import {
  TimedActionPlaybackController,
  parseTimedActionPayload,
  type TimedActionDriver,
} from '../timedActionPlugin';

describe('timed-action plugin boundary', () => {
  it('rejects unsafe commands before a driver receives them', () => {
    expect(() => parseTimedActionPayload({ actions: [{ at: -1, pos: 50 }] })).toThrow();
    expect(() => parseTimedActionPayload({ actions: [{ at: 1, pos: 101 }] })).toThrow();
  });

  it('synchronizes normalized tracks and stops through the replaceable driver', async () => {
    const send = vi.fn().mockResolvedValue(undefined);
    const stop = vi.fn().mockResolvedValue(undefined);
    const driver: TimedActionDriver = {
      id: 'test-driver',
      connect: vi.fn().mockResolvedValue(undefined),
      capabilities: () => ({
        axes: new Set(['stroke']),
        minimumPosition: 0,
        maximumPosition: 100,
        maximumPositionChangePerSecond: Number.MAX_SAFE_INTEGER,
      }),
      send,
      stop,
      disconnect: vi.fn().mockResolvedValue(undefined),
    };
    const controller = new TimedActionPlaybackController(driver, [
      {
        axis: 'stroke',
        offsetMs: 100,
        actions: [
          { at: 100, pos: 10 },
          { at: 500, pos: 90 },
        ],
      },
    ]);

    await controller.sync(0);
    await controller.sync(0.4);
    await controller.seek(0);
    await controller.stop();

    expect(send).toHaveBeenNthCalledWith(1, 'stroke', 10, expect.any(AbortSignal));
    expect(send).toHaveBeenNthCalledWith(2, 'stroke', 90, expect.any(AbortSignal));
    expect(send).toHaveBeenNthCalledWith(3, 'stroke', 10, expect.any(AbortSignal));
    expect(stop).toHaveBeenCalledTimes(2);
  });

  it('serializes a deferred send before emergency stop and cancels later commands', async () => {
    let releaseSend: (() => void) | undefined;
    const events: string[] = [];
    const driver: TimedActionDriver = {
      id: 'deferred-driver',
      connect: vi.fn().mockResolvedValue(undefined),
      capabilities: () => ({
        axes: new Set(['stroke', 'twist']),
        minimumPosition: 0,
        maximumPosition: 100,
        maximumPositionChangePerSecond: 1_000,
      }),
      send: vi.fn(async (axis, _position, signal) => {
        events.push(`send:${axis}:start`);
        await new Promise<void>((resolve, reject) => {
          releaseSend = resolve;
          signal.addEventListener(
            'abort',
            () => reject(new DOMException('cancelled', 'AbortError')),
            {
              once: true,
            }
          );
        });
        events.push(`send:${axis}:done`);
      }),
      stop: vi.fn(async () => events.push('stop')),
      disconnect: vi.fn().mockResolvedValue(undefined),
    };
    const controller = new TimedActionPlaybackController(driver, [
      { axis: 'stroke', offsetMs: 0, actions: [{ at: 0, pos: 50 }] },
      { axis: 'twist', offsetMs: 0, actions: [{ at: 0, pos: 50 }] },
    ]);

    const syncing = controller.sync(0);
    await Promise.resolve();
    const stopping = controller.stop();
    releaseSend?.();
    await expect(syncing).rejects.toMatchObject({ name: 'AbortError' });
    await stopping;

    expect(events).toContain('stop');
    expect(events).not.toContain('send:twist:start');
    expect(events.at(-1)).toBe('stop');
  });

  it('coalesces slow-driver updates and rate-limits against physical dispatch time', async () => {
    let releaseFirst: (() => void) | undefined;
    let sends = 0;
    const clock = vi.spyOn(performance, 'now').mockReturnValueOnce(0).mockReturnValue(100);
    const send = vi.fn(async () => {
      sends += 1;
      if (sends === 1) await new Promise<void>((resolve) => (releaseFirst = resolve));
    });
    const driver: TimedActionDriver = {
      id: 'slow-driver',
      connect: vi.fn().mockResolvedValue(undefined),
      capabilities: () => ({
        axes: new Set(['stroke']),
        minimumPosition: 0,
        maximumPosition: 100,
        maximumPositionChangePerSecond: 100,
      }),
      send,
      stop: vi.fn().mockResolvedValue(undefined),
      disconnect: vi.fn().mockResolvedValue(undefined),
    };
    const controller = new TimedActionPlaybackController(driver, [
      {
        axis: 'stroke',
        offsetMs: 0,
        actions: [
          { at: 0, pos: 0 },
          { at: 100, pos: 10 },
          { at: 200, pos: 20 },
          { at: 300, pos: 30 },
        ],
      },
    ]);

    const first = controller.sync(0);
    await Promise.resolve();
    const staleOne = controller.sync(0.1);
    const staleTwo = controller.sync(0.2);
    const latest = controller.sync(0.3);
    releaseFirst?.();
    await Promise.all([first, staleOne, staleTwo, latest]);

    expect(send).toHaveBeenCalledTimes(2);
    expect(send.mock.calls[1][1]).toBe(10);
    clock.mockRestore();
  });
});
