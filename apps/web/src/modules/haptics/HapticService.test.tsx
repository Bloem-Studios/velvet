import React, { useEffect } from 'react';
import { act, render, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { HapticService } from './HapticService';
import { HandyDevice } from './HandyDevice';
import { LovenseDevice } from './LovenseDevice';
import { HapticProvider, useHaptics } from '../../app/context/HapticProvider';

const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((yes) => {
    resolve = yes;
  });
  return { promise, resolve };
};
const actions = [
  { at: 0, pos: 0 },
  { at: 1000, pos: 100 },
];
beforeEach(() => localStorage.clear());
afterEach(async () => {
  // Finish commands already queued against the controlled transport before
  // restoring fetch; disposal remains asynchronous in React cleanup.
  await act(async () => {});
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it.each(['clear', 'dispose', 'disconnect', 'replacement'] as const)(
  'does not publish or set up a late script after %s',
  async (retire) => {
    const response = deferred<Response>();
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockReturnValueOnce(response.promise)
        .mockResolvedValue(new Response(JSON.stringify({ actions })))
    );
    vi.spyOn(HandyDevice.prototype, 'isConnected').mockReturnValue(true);
    const setup = vi.spyOn(HandyDevice.prototype, 'setupFunscript').mockResolvedValue(true);
    vi.spyOn(HandyDevice.prototype, 'stopPlayback').mockResolvedValue();
    const service = new HapticService();
    const old = service.loadFunscript('a');
    if (retire === 'clear') service.clearFunscript();
    if (retire === 'dispose') service.dispose();
    if (retire === 'disconnect') service.disconnectAll();
    if (retire === 'replacement') await service.loadFunscript('b');
    const setupCount = setup.mock.calls.length;
    response.resolve(new Response(JSON.stringify({ actions: [{ at: 500, pos: 10 }] })));
    expect(await old).toBe(false);
    expect(setup).toHaveBeenCalledTimes(setupCount);
    expect(service.getState().funscriptLoaded).toBe(retire === 'replacement');
    service.dispose();
  }
);

it('replaces the sync attachment and stops every owned timer and old video listener', () => {
  vi.useFakeTimers();
  vi.spyOn(HandyDevice.prototype, 'isConnected').mockReturnValue(true);
  vi.spyOn(HandyDevice.prototype, 'stopPlayback').mockResolvedValue();
  const start = vi.spyOn(HandyDevice.prototype, 'startPlayback').mockResolvedValue();
  const service = new HapticService();
  const first = document.createElement('video');
  const second = document.createElement('video');
  service.startSync(first);
  service.startSync(second);
  expect(vi.getTimerCount()).toBe(1);
  first.dispatchEvent(new Event('play'));
  expect(start).not.toHaveBeenCalled();
  service.stopSync();
  expect(vi.getTimerCount()).toBe(0);
  second.dispatchEvent(new Event('play'));
  expect(start).not.toHaveBeenCalled();
  service.dispose();
});

it('keeps provider commands stable when script state changes so consumers do not reload in a loop', async () => {
  const request = vi
    .fn()
    .mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ actions }))));
  vi.stubGlobal('fetch', request);
  let latest!: ReturnType<typeof useHaptics>;
  function Consumer() {
    latest = useHaptics();
    const { loadFunscript } = latest;
    useEffect(() => {
      void loadFunscript('scene');
    }, [loadFunscript]);
    return null;
  }
  const view = render(
    <HapticProvider>
      <Consumer />
    </HapticProvider>
  );
  await waitFor(() => expect(latest.state.funscriptLoaded).toBe(true));
  expect(request).toHaveBeenCalledTimes(1);
  view.unmount();
});

it.each(['Handy', 'Lovense'] as const)(
  'does not reconnect %s after disconnect while discovery is pending',
  async (kind) => {
    const response = deferred<Response>();
    vi.stubGlobal(
      'fetch',
      vi.fn().mockReturnValueOnce(response.promise).mockResolvedValue(new Response('{}'))
    );
    const device = kind === 'Handy' ? new HandyDevice() : new LovenseDevice();
    const connection =
      device instanceof HandyDevice
        ? device.connect('key')
        : device.connect({ domain: 'local.example', httpsPort: '443', platform: 'velvet' });
    device.disconnect();
    response.resolve(
      new Response(
        JSON.stringify(
          kind === 'Handy' ? { connected: true } : { code: 200, data: { toy: { status: 1 } } }
        )
      )
    );
    expect(await connection).toBe(false);
    expect(device.isConnected()).toBe(false);
    device.dispose();
  }
);

it('does not continue Handy script setup after disconnect during the mode request', async () => {
  const mode = deferred<Response>();
  const request = vi.fn().mockImplementation((url: string) => {
    if (url.endsWith('/mode2')) return mode.promise;
    return Promise.resolve(new Response('{}'));
  });
  vi.stubGlobal('fetch', request);
  const device = new HandyDevice();
  expect(await device.connect('key')).toBe(true);
  const setup = device.setupFunscript(actions);
  await waitFor(() =>
    expect(request.mock.calls.some(([url]) => url.endsWith('/mode2'))).toBe(true)
  );
  device.disconnect();
  mode.resolve(new Response('{}'));
  await setup;
  expect(request.mock.calls.some(([url]) => url.endsWith('/hssp/setup'))).toBe(false);
  device.dispose();
});

it('waits for setup and retires an older upload before publishing the replacement script', async () => {
  const oldMode = deferred<Response>();
  const modes: string[] = [];
  const uploads: unknown[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      if (url.startsWith('/deovr/funscript/')) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              actions: url.endsWith('/a')
                ? [
                    { at: 0, pos: 10 },
                    { at: 100, pos: 20 },
                  ]
                : actions,
            })
          )
        );
      }
      if (url.endsWith('/mode2')) {
        modes.push(url);
        if (modes.length === 1) return oldMode.promise;
      }
      if (url.endsWith('/hssp/setup')) uploads.push(JSON.parse(String(init?.body)).actions);
      return Promise.resolve(new Response('{}'));
    })
  );
  const service = new HapticService();
  expect(await service.connectHandy('key')).toBe(true);
  const a = service.loadFunscript('a');
  await waitFor(() => expect(modes).toHaveLength(1));
  expect(service.getState().funscriptLoaded).toBe(false);
  const b = service.loadFunscript('b');
  oldMode.resolve(new Response('{}'));
  expect(await a).toBe(false);
  expect(await b).toBe(true);
  expect(uploads).toEqual([actions]);
  service.dispose();
});

it('clearing a script retires setup already waiting on the device and detaches video output', async () => {
  const mode = deferred<Response>();
  const urls: string[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation((url: string) => {
      urls.push(url);
      if (url.startsWith('/deovr/funscript/'))
        return Promise.resolve(new Response(JSON.stringify({ actions })));
      if (url.endsWith('/mode2')) return mode.promise;
      return Promise.resolve(new Response('{}'));
    })
  );
  const service = new HapticService();
  expect(await service.connectHandy('key')).toBe(true);
  const video = document.createElement('video');
  service.startSync(video);
  const loading = service.loadFunscript('a');
  await waitFor(() => expect(urls.some((url) => url.endsWith('/mode2'))).toBe(true));
  service.clearFunscript();
  mode.resolve(new Response('{}'));
  await loading;
  video.dispatchEvent(new Event('play'));
  await Promise.resolve();
  expect(urls.some((url) => url.endsWith('/hssp/setup') || url.endsWith('/hssp/start'))).toBe(
    false
  );
  expect(service.getState()).toMatchObject({ funscriptLoaded: false, syncing: false });
  service.dispose();
});

it.each(['Handy', 'Lovense'] as const)(
  'orders %s stop after an in-flight start, including after disconnect and reconnect',
  async (kind) => {
    const start = deferred<Response>();
    const issued: { destination: string; command: string }[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        const command = kind === 'Handy' ? url.split('/').at(-1)! : body.action || body.command;
        const destination =
          kind === 'Handy'
            ? String((init?.headers as Record<string, string>)?.['X-Connection-Key'])
            : new URL(url).hostname;
        if (['start', 'stop', 'Play', 'Stop', 'Vibrate:0'].includes(command))
          issued.push({ destination, command });
        if (command === 'start' || command === 'Play') return start.promise;
        return Promise.resolve(
          new Response(
            JSON.stringify(kind === 'Handy' ? {} : { code: 200, data: { toy: { status: 1 } } })
          )
        );
      })
    );
    const device = kind === 'Handy' ? new HandyDevice() : new LovenseDevice();
    if (device instanceof HandyDevice) {
      await device.connect('old-key');
      await device.setupFunscript(actions);
    } else {
      await device.connect({ domain: 'old.example', httpsPort: '443', platform: 'velvet' });
      await device.setupPattern(actions);
    }
    const playing = device instanceof HandyDevice ? device.startPlayback() : device.startPattern();
    await waitFor(() => expect(issued).toHaveLength(1));
    device.disconnect();
    if (device instanceof HandyDevice) await device.connect('new-key');
    else await device.connect({ domain: 'new.example', httpsPort: '443', platform: 'velvet' });
    // A disconnected caller must still drain the stop for the retired endpoint,
    // after its already-issued start settles and before using the new endpoint.
    expect(issued).toHaveLength(1);
    start.resolve(new Response(JSON.stringify(kind === 'Handy' ? {} : { code: 200 })));
    await playing;
    await waitFor(() =>
      expect(issued.some((item) => item.command === 'stop' || item.command === 'Stop')).toBe(true)
    );
    expect(
      issued.every((item) => item.destination === (kind === 'Handy' ? 'old-key' : 'old.example'))
    ).toBe(true);
    device.dispose();
  }
);

it('starts an already-playing attachment at its current position after script setup', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ actions }))))
  );
  vi.spyOn(HandyDevice.prototype, 'isConnected').mockReturnValue(true);
  vi.spyOn(LovenseDevice.prototype, 'isConnected').mockReturnValue(true);
  vi.spyOn(HandyDevice.prototype, 'setupFunscript').mockResolvedValue(true);
  vi.spyOn(LovenseDevice.prototype, 'setupPattern').mockResolvedValue(true);
  vi.spyOn(HandyDevice.prototype, 'stopPlayback').mockResolvedValue();
  vi.spyOn(LovenseDevice.prototype, 'stopPattern').mockResolvedValue();
  const handy = vi.spyOn(HandyDevice.prototype, 'startPlayback').mockResolvedValue();
  const lovense = vi.spyOn(LovenseDevice.prototype, 'startPattern').mockResolvedValue();
  const service = new HapticService();
  await service.loadFunscript('a');
  const video = document.createElement('video');
  video.currentTime = 2.5;
  Object.defineProperty(video, 'paused', { value: false });
  service.startSync(video);
  expect(handy).toHaveBeenCalledWith(2500, expect.any(AbortSignal));
  expect(lovense).toHaveBeenCalledWith(2500, expect.any(AbortSignal));
  service.dispose();
});

it('times out a stalled Lovense response body and lets the queued stop drain', async () => {
  vi.useFakeTimers();
  const issued: string[] = [];
  let failBody!: () => void;
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation((_url: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body));
      issued.push(body.action || body.command);
      if (body.action === 'Play') {
        return Promise.resolve({
          json: () =>
            new Promise((_yes, no) => {
              failBody = () => no(new DOMException('aborted', 'AbortError'));
              init?.signal?.addEventListener('abort', failBody, { once: true });
            }),
        });
      }
      return Promise.resolve(
        new Response(JSON.stringify({ code: 200, data: { toy: { status: 1 } } }))
      );
    })
  );
  vi.spyOn(console, 'warn').mockImplementation(() => {});
  const device = new LovenseDevice();
  await device.connect({ domain: 'local.example', httpsPort: '443', platform: 'velvet' });
  const playing = device.startPattern();
  await vi.advanceTimersByTimeAsync(0);
  const stopping = device.stopPattern();
  try {
    await vi.advanceTimersByTimeAsync(10000);
    expect(issued.at(-1)).toBe('Stop');
  } finally {
    failBody();
    await playing;
    await stopping;
  }
});

it.each(['Handy', 'Lovense'] as const)(
  'does not announce a script as ready when %s setup fails, and permits retry',
  async (kind) => {
    let attempts = 0;
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (url.startsWith('/deovr/funscript/'))
          return Promise.resolve(new Response(JSON.stringify({ actions })));
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        if (url.endsWith('/hssp/setup') || body.action === 'Setup') {
          attempts++;
          if (attempts === 1)
            return Promise.resolve(
              new Response(
                JSON.stringify(kind === 'Handy' ? { error: 'setup failed' } : { code: 500 })
              )
            );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify(kind === 'Handy' ? {} : { code: 200, data: { toy: { status: 1 } } })
          )
        );
      })
    );
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    const service = new HapticService();
    if (kind === 'Handy') await service.connectHandy('key');
    else
      await service.connectLovense({
        domain: 'local.example',
        httpsPort: '443',
        platform: 'velvet',
      });
    expect(await service.loadFunscript('a')).toBe(false);
    expect(service.getState().funscriptLoaded).toBe(false);
    expect(await service.loadFunscript('a')).toBe(true);
    expect(service.getState().funscriptLoaded).toBe(true);
    service.dispose();
  }
);

it.each(['Handy', 'Lovense'] as const)(
  'drops a queued %s start when its video/script owner is cleared',
  async (kind) => {
    const paused = deferred<Response>();
    const commands: string[] = [];
    let holdPause = false;
    let held = false;
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (url.startsWith('/deovr/funscript/'))
          return Promise.resolve(new Response(JSON.stringify({ actions })));
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        const command = kind === 'Handy' ? url.split('/').at(-1)! : body.action || body.command;
        commands.push(command);
        if (holdPause && !held && command === (kind === 'Handy' ? 'pause' : 'Stop')) {
          held = true;
          return paused.promise;
        }
        return Promise.resolve(
          new Response(
            JSON.stringify(kind === 'Handy' ? {} : { code: 200, data: { toy: { status: 1 } } })
          )
        );
      })
    );
    const service = new HapticService();
    if (kind === 'Handy') await service.connectHandy('key');
    else
      await service.connectLovense({
        domain: 'local.example',
        httpsPort: '443',
        platform: 'velvet',
      });
    await service.loadFunscript('a');
    const video = document.createElement('video');
    service.startSync(video);
    holdPause = true;
    video.dispatchEvent(new Event('pause'));
    await waitFor(() => expect(held).toBe(true));
    video.dispatchEvent(new Event('play'));
    const stops = commands.filter(
      (command) => command === (kind === 'Handy' ? 'stop' : 'Stop')
    ).length;
    service.clearFunscript();
    paused.resolve(new Response(JSON.stringify(kind === 'Handy' ? {} : { code: 200 })));
    await waitFor(() =>
      expect(
        commands.filter((command) => command === (kind === 'Handy' ? 'stop' : 'Stop')).length
      ).toBeGreaterThan(stops)
    );
    expect(commands).not.toContain(kind === 'Handy' ? 'start' : 'Play');
    service.dispose();
  }
);
