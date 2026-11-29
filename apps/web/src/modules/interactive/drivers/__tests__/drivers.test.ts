import { describe, expect, it, vi } from 'vitest';

import type { TimedActionDriverContext, TimedActionTrack } from '../../timedActionPlugin';
import {
  averageClockOffset,
  HANDY_API,
  HANDY_HOSTING_UPLOAD,
  HandyDriver,
  handyCsv,
} from '../handy';
import { IntifaceDriver, type SocketLike } from '../intiface';
import { lovenseCommandUrl, lovenseLevel, LovenseDriver } from '../lovense';

const context = (settings: Record<string, string>, mint = vi.fn()): TimedActionDriverContext => ({
  settings,
  mintDeviceLink: mint,
});

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

const track: TimedActionTrack = {
  axis: 'stroke',
  offsetMs: 0,
  actions: [
    { at: 0, pos: 10 },
    { at: 500, pos: 90 },
  ],
  resource: {
    assetId: 'a',
    axis: 'stroke',
    url: '/api/v1/playback-sessions/s/resources/r1',
    contentType: 'application/prs.funscript+json',
    checksumSha256: 'b'.repeat(64),
    sizeBytes: 10,
    bindingOffsetMs: 0,
    parserVersion: 'funscript-v1',
    detectedVersion: '1.0',
  },
};

// A recorded-shape fake of Handy's API v3 and hosting service.
const handyFake = () => {
  let clock = 1_000;
  const calls: { url: string; method: string; body?: unknown; headers?: Record<string, string> }[] =
    [];
  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const body = typeof init?.body === 'string' ? (JSON.parse(init.body) as unknown) : init?.body;
    calls.push({
      url,
      method: init?.method ?? 'GET',
      body,
      headers: init?.headers as Record<string, string>,
    });
    clock += 20;
    if (url === `${HANDY_API}/info`)
      return json({ result: { fw_version: '4.0.0', hw_model_name: 'H01' } });
    if (url === `${HANDY_API}/servertime`) return json({ server_time: clock + 5_000 - 10 });
    if (url === HANDY_HOSTING_UPLOAD) return json({ url: 'https://hosting.example/script.csv' });
    return json({ result: 'ok' });
  }) as unknown as typeof fetch;
  return { fetchImpl, calls, now: () => clock };
};

describe('Handy driver', () => {
  it('converts scripts to at,pos CSV', () => {
    expect(handyCsv(track.actions)).toBe('0,10\n500,90\n');
  });

  it('averages the server clock offset and drops slow round trips', () => {
    const offset = averageClockOffset([
      { sentAt: 0, receivedAt: 20, serverTime: 5_010 },
      { sentAt: 100, receivedAt: 120, serverTime: 5_110 },
      { sentAt: 200, receivedAt: 900, serverTime: 9_999 },
    ]);
    expect(offset).toBe(5_000);
  });

  it('uploads a CSV, sets up HSSP and plays at the synchronized server time', async () => {
    const fake = handyFake();
    const driver = new HandyDriver(
      context({ connectionKey: 'abcdef', applicationId: 'app-id' }),
      fake.fetchImpl,
      fake.now
    );
    await driver.connect(new AbortController().signal);
    expect(fake.calls.filter((call) => call.url.endsWith('/servertime'))).toHaveLength(30);
    expect(fake.calls[0].headers).toMatchObject({
      'X-Connection-Key': 'abcdef',
      'X-Api-Key': 'app-id',
    });
    await driver.load([track], new AbortController().signal);
    expect(fake.calls.some((call) => call.url === HANDY_HOSTING_UPLOAD)).toBe(true);
    expect(fake.calls.find((call) => call.url.endsWith('/mode2'))?.body).toEqual({ mode: 1 });
    expect(fake.calls.find((call) => call.url.endsWith('/hssp/setup'))?.body).toEqual({
      url: 'https://hosting.example/script.csv',
    });
    await driver.play(1_200, 1.5, new AbortController().signal);
    const play = fake.calls.find((call) => call.url.endsWith('/hssp/play'))?.body as Record<
      string,
      number
    >;
    expect(play.start_time).toBe(1_200);
    expect(play.playback_rate).toBe(1.5);
    // The fake server runs 5 s ahead; the estimate lands within one round trip.
    expect(Math.abs(play.server_time - (fake.now() + 5_000))).toBeLessThanOrEqual(20);
    await driver.stop();
    expect(fake.calls.at(-1)?.url).toBe(`${HANDY_API}/hssp/stop`);
  });

  it('hands the device a short-lived link instead of uploading when asked', async () => {
    const fake = handyFake();
    const mint = vi.fn().mockResolvedValue({
      url: 'https://velvet.example/api/v1/timed-action-links/t/script.funscript',
      csvUrl: 'https://velvet.example/api/v1/timed-action-links/t/script.csv',
      expiresAt: '2026-11-29T12:10:00Z',
    });
    const driver = new HandyDriver(
      context({ connectionKey: 'abcdef', delivery: 'link' }, mint),
      fake.fetchImpl,
      fake.now
    );
    await driver.load([track], new AbortController().signal);
    expect(mint).toHaveBeenCalledWith(track.resource, expect.any(AbortSignal));
    expect(fake.calls.some((call) => call.url === HANDY_HOSTING_UPLOAD)).toBe(false);
    const setup = fake.calls.find((call) => call.url.endsWith('/hssp/setup'))?.body as {
      url: string;
    };
    expect(setup.url).toBe('https://velvet.example/api/v1/timed-action-links/t/script.csv');
    expect(setup.url).not.toMatch(/session|token=|key=/i);
  });

  it('refuses to connect without a connection key', async () => {
    await expect(
      new HandyDriver(context({}), handyFake().fetchImpl).connect(new AbortController().signal)
    ).rejects.toThrow();
  });
});

// A scripted Intiface Central speaking Buttplug v3.
class FakeIntiface implements SocketLike {
  readyState = 0;
  sent: Record<string, Record<string, unknown>>[] = [];
  onopen: ((event: Event) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  silent = false;

  constructor() {
    setTimeout(() => {
      this.readyState = 1;
      this.onopen?.(new Event('open'));
    });
  }

  send(data: string) {
    const [message] = JSON.parse(data) as Record<string, { Id: number }>[];
    this.sent.push(message);
    const [type, body] = Object.entries(message)[0];
    if (this.silent) return;
    const reply =
      type === 'RequestServerInfo'
        ? { ServerInfo: { Id: body.Id, ServerName: 'Fake', MessageVersion: 3, MaxPingTime: 0 } }
        : type === 'RequestDeviceList'
          ? {
              DeviceList: {
                Id: body.Id,
                Devices: [
                  {
                    DeviceIndex: 0,
                    DeviceName: 'Stroker',
                    DeviceMessages: { LinearCmd: [{ StepCount: 100 }] },
                  },
                  {
                    DeviceIndex: 1,
                    DeviceName: 'Vibe',
                    DeviceMessages: { ScalarCmd: [{ ActuatorType: 'Vibrate', StepCount: 20 }] },
                  },
                ],
              },
            }
          : { Ok: { Id: body.Id } };
    setTimeout(() =>
      this.onmessage?.(new MessageEvent('message', { data: JSON.stringify([reply]) }))
    );
  }

  close() {
    this.readyState = 3;
  }
}

describe('Intiface driver', () => {
  it('handshakes, moves strokers, scales vibration from speed and stops all devices', async () => {
    const socket = new FakeIntiface();
    const driver = new IntifaceDriver(context({ address: 'ws://127.0.0.1:12345' }), () => socket);
    await driver.connect(new AbortController().signal);
    expect(driver.capabilities().axes.has('stroke')).toBe(true);
    expect(driver.capabilities().timedMoves).toBe(true);
    await driver.send('stroke', 0, new AbortController().signal, { durationMs: 100 });
    await driver.send('stroke', 40, new AbortController().signal, { durationMs: 200 });
    const linear = socket.sent.filter((message) => 'LinearCmd' in message).at(-1)?.LinearCmd;
    expect(linear).toMatchObject({
      DeviceIndex: 0,
      Vectors: [{ Index: 0, Duration: 200, Position: 0.4 }],
    });
    const scalar = socket.sent.filter((message) => 'ScalarCmd' in message).at(-1)?.ScalarCmd;
    expect(scalar).toMatchObject({
      DeviceIndex: 1,
      Scalars: [{ Index: 0, Scalar: 0.5, ActuatorType: 'Vibrate' }],
    });
    await driver.stop();
    expect(Object.keys(socket.sent.at(-1) ?? {})).toEqual(['StopAllDevices']);
    await driver.disconnect();
    expect(socket.readyState).toBe(3);
  });

  it('rejects pending commands when the connection closes', async () => {
    const socket = new FakeIntiface();
    const driver = new IntifaceDriver(context({}), () => socket);
    await driver.connect(new AbortController().signal);
    socket.silent = true;
    const pending = driver.send('stroke', 50, new AbortController().signal, { durationMs: 100 });
    socket.onclose?.(new CloseEvent('close'));
    await expect(pending).rejects.toThrow();
  });

  it('accepts only WebSocket addresses', async () => {
    const driver = new IntifaceDriver(
      context({ address: 'http://127.0.0.1:12345' }),
      () => new FakeIntiface()
    );
    await expect(driver.connect(new AbortController().signal)).rejects.toThrow();
  });
});

describe('Lovense driver', () => {
  it('maps stroke speed and vibrate positions to levels', () => {
    expect(lovenseLevel('vibrate', 50, 0, 100)).toBe(10);
    expect(lovenseLevel('stroke', 40, 0, 100)).toBe(20);
    expect(lovenseLevel('stroke', 50, 50, 100)).toBe(0);
    expect(lovenseCommandUrl('https://192-168-1-2.lovense.club:30010/')).toBe(
      'https://192-168-1-2.lovense.club:30010/command'
    );
  });

  it('finds toys, sends only changed levels, and stops', async () => {
    const bodies: Record<string, unknown>[] = [];
    const fetchImpl = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
      bodies.push(body);
      if (body.command === 'GetToys') {
        return json({
          code: 200,
          data: { toys: JSON.stringify({ t1: { name: 'lush', status: 1 } }) },
        });
      }
      return json({ code: 200, type: 'OK' });
    }) as unknown as typeof fetch;
    const driver = new LovenseDriver(
      context({ address: 'https://192-168-1-2.lovense.club:30010' }),
      fetchImpl
    );
    await driver.connect(new AbortController().signal);
    await driver.send('vibrate', 50, new AbortController().signal, { durationMs: 100 });
    await driver.send('vibrate', 51, new AbortController().signal, { durationMs: 100 });
    expect(bodies.filter((body) => body.command === 'Function')).toHaveLength(1);
    expect(bodies[1]).toMatchObject({ command: 'Function', action: 'Vibrate:10' });
    await driver.stop();
    expect(bodies.at(-1)).toMatchObject({ command: 'Function', action: 'Stop' });
  });

  it('fails to connect when no toy is connected', async () => {
    const fetchImpl = vi.fn(async () =>
      json({ code: 200, data: { toys: '{}' } })
    ) as unknown as typeof fetch;
    const driver = new LovenseDriver(context({ address: 'https://127.0.0.1:30010' }), fetchImpl);
    await expect(driver.connect(new AbortController().signal)).rejects.toThrow();
  });
});
