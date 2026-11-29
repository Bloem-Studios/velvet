import { describe, expect, it, vi } from 'vitest';

import type { TimedActionDriverContext, TimedActionTrack } from '../../timedActionPlugin';
import {
  averageClockOffset,
  FIRMWARE_4_NEEDS_KEY,
  HANDY_API,
  HANDY_API_V2,
  HANDY_HOSTING_UPLOAD,
  HandyDriver,
  handyCsv,
  handyFirmwareMajor,
  publicHttpsUrl,
} from '../handy';
import { lovenseDirectEnabled } from '../index';
import { IntifaceDriver, type SocketLike } from '../intiface';
import { lovenseCommandUrl, LovenseDriver, lovenseStrength, parseLovenseToys } from '../lovense';
import { listTimedActionPlugins } from '../../timedActionPlugin';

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

// Spec-shaped fakes of Handy's API v3, legacy API v2 and hosting service.
const handyFake = (v2Firmware = '3.2.1-abc') => {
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
    if (url === `${HANDY_API_V2}/info`)
      return json({
        fwVersion: v2Firmware,
        fwStatus: 0,
        hwVersion: 1,
        model: 'H01',
        branch: 'master',
        sessionId: 's',
      });
    if (url === `${HANDY_API_V2}/servertime`) return json({ serverTime: clock + 5_000 - 10 });
    if (url === HANDY_HOSTING_UPLOAD) return json({ url: 'https://hosting.example/script.csv' });
    return json({ result: 0 });
  }) as unknown as typeof fetch;
  return { fetchImpl, calls, now: () => clock };
};

const link = (csvUrl: string) =>
  vi.fn().mockResolvedValue({
    url: csvUrl.replace('.csv', '.funscript'),
    csvUrl,
    expiresAt: '2026-11-29T12:10:00Z',
  });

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

  it('reads firmware majors and public HTTPS addresses', () => {
    expect(handyFirmwareMajor('3.1.0-a28b8bb')).toBe(3);
    expect(handyFirmwareMajor('4.0.0')).toBe(4);
    expect(handyFirmwareMajor(undefined)).toBe(0);
    expect(publicHttpsUrl('https://velvet.example/x.csv')).toBe(true);
    for (const url of [
      'http://velvet.example/x.csv',
      'https://192.168.1.4/x.csv',
      'https://10.0.0.2/x.csv',
      'https://172.20.0.2/x.csv',
      'https://100.64.1.1/x.csv',
      'https://velvet.local/x.csv',
      'https://localhost/x.csv',
      'https://[::1]/x.csv',
      'https://[fd00::1]/x.csv',
      'not a url',
    ]) {
      expect(publicHttpsUrl(url)).toBe(false);
    }
  });

  it('uses v3 with an Application ID: uploads, sets up HSSP and plays at server time', async () => {
    const fake = handyFake();
    const driver = new HandyDriver(
      context({ connectionKey: 'abcdef', applicationId: 'app-id' }),
      fake.fetchImpl,
      fake.now
    );
    expect(driver.api).toBe('v3');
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

  it('uses the legacy v2 API for firmware 3 without an Application ID', async () => {
    const fake = handyFake();
    const driver = new HandyDriver(context({ connectionKey: 'abcdef' }), fake.fetchImpl, fake.now);
    expect(driver.api).toBe('v2');
    expect(driver.capabilities().rateScaling).toBe(false);
    await driver.connect(new AbortController().signal);
    expect(fake.calls.every((call) => !call.url.startsWith(HANDY_API + '/'))).toBe(true);
    expect(fake.calls[0]).toMatchObject({ url: `${HANDY_API_V2}/info`, method: 'GET' });
    expect(fake.calls[0].headers).toEqual({
      Accept: 'application/json',
      'X-Connection-Key': 'abcdef',
    });
    expect(fake.calls.filter((call) => call.url === `${HANDY_API_V2}/servertime`)).toHaveLength(30);
    await driver.load([track], new AbortController().signal);
    expect(fake.calls.find((call) => call.url === `${HANDY_API_V2}/mode`)).toMatchObject({
      method: 'PUT',
      body: { mode: 1 },
    });
    expect(fake.calls.find((call) => call.url === `${HANDY_API_V2}/hssp/setup`)?.body).toEqual({
      url: 'https://hosting.example/script.csv',
    });
    await driver.play(1_200, 1, new AbortController().signal);
    const play = fake.calls.find((call) => call.url === `${HANDY_API_V2}/hssp/play`)
      ?.body as Record<string, number>;
    expect(Object.keys(play).sort()).toEqual(['estimatedServerTime', 'startTime']);
    expect(play.startTime).toBe(1_200);
    expect(Math.abs(play.estimatedServerTime - (fake.now() + 5_000))).toBeLessThanOrEqual(20);
    const before = fake.calls.length;
    await driver.resync(5_000, 1, new AbortController().signal);
    expect(fake.calls).toHaveLength(before);
    await driver.stop();
    expect(fake.calls.at(-1)).toMatchObject({ url: `${HANDY_API_V2}/hssp/stop`, method: 'PUT' });
  });

  it('asks for an Application ID when firmware 4 has none', async () => {
    const fake = handyFake('4.0.2');
    const driver = new HandyDriver(context({ connectionKey: 'abcdef' }), fake.fetchImpl, fake.now);
    await expect(driver.connect(new AbortController().signal)).rejects.toThrow(
      FIRMWARE_4_NEEDS_KEY
    );
    expect(fake.calls).toHaveLength(1);
  });

  it('on v2 the device fetches the link itself, even on a local address', async () => {
    const fake = handyFake();
    const mint = link('http://192.168.1.4:8080/api/v1/timed-action-links/t/script.csv');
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
    expect(setup.url).toBe('http://192.168.1.4:8080/api/v1/timed-action-links/t/script.csv');
    expect(setup.url).not.toMatch(/session|token=|key=/i);
  });

  it('on v3 uses the link only on a public HTTPS address and uploads otherwise', async () => {
    const publicLink = handyFake();
    const mint = link('https://velvet.example/api/v1/timed-action-links/t/script.csv');
    await new HandyDriver(
      context({ connectionKey: 'abcdef', applicationId: 'app', delivery: 'link' }, mint),
      publicLink.fetchImpl,
      publicLink.now
    ).load([track], new AbortController().signal);
    expect(publicLink.calls.some((call) => call.url === HANDY_HOSTING_UPLOAD)).toBe(false);

    for (const failing of [
      link('https://192.168.1.4/api/v1/timed-action-links/t/script.csv'),
      vi.fn().mockRejectedValue(new Error('device_link_unavailable')),
    ]) {
      const fake = handyFake();
      await new HandyDriver(
        context({ connectionKey: 'abcdef', applicationId: 'app', delivery: 'link' }, failing),
        fake.fetchImpl,
        fake.now
      ).load([track], new AbortController().signal);
      expect(fake.calls.find((call) => call.url.endsWith('/hssp/setup'))?.body).toEqual({
        url: 'https://hosting.example/script.csv',
      });
    }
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
  const lovenseFake = (toys: unknown) => {
    const bodies: Record<string, unknown>[] = [];
    const headers: Record<string, string>[] = [];
    const fetchImpl = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
      bodies.push(body);
      headers.push(init?.headers as Record<string, string>);
      if (body.command === 'GetToys') return json({ code: 200, data: { toys } });
      return json({ code: 200, type: 'OK' });
    }) as unknown as typeof fetch;
    const driver = new LovenseDriver(
      context({ address: 'https://192-168-1-2.lovense.club:30010' }),
      fetchImpl
    );
    return { driver, bodies, headers };
  };
  const signal = () => new AbortController().signal;

  it('is off unless the build turns it on', () => {
    expect(lovenseDirectEnabled({})).toBe(false);
    expect(lovenseDirectEnabled({ VITE_INTERACTIVE_LOVENSE_DIRECT: 'true' })).toBe(true);
    expect(listTimedActionPlugins().map((plugin) => plugin.id)).not.toContain(
      'app.velvet.interactive.lovense'
    );
  });

  it('maps levels and speeds, and builds the command address', () => {
    expect(lovenseStrength('level', 50, 0, 100)).toBe(0.5);
    expect(lovenseStrength('speed', 40, 0, 100)).toBe(1);
    expect(lovenseStrength('speed', 50, 50, 100)).toBe(0);
    expect(lovenseCommandUrl('https://192-168-1-2.lovense.club:30010/')).toBe(
      'https://192-168-1-2.lovense.club:30010/command'
    );
  });

  it('reads toy functions, old string answers and position toys', () => {
    const toys = parseLovenseToys(
      JSON.stringify({
        a: {
          id: 'a',
          name: 'nora',
          shortFunctionNames: ['v', 'r'],
          fullFunctionNames: ['Vibrate', 'Rotate'],
        },
        b: { id: 'b', name: 'lush' },
        c: { id: 'c', name: 'Solace Pro', fullFunctionNames: ['Thrusting'] },
      })
    );
    expect(toys.map((toy) => [toy.id, [...toy.functions].sort(), toy.position])).toEqual([
      ['a', ['Rotate', 'Vibrate'], false],
      ['b', ['Vibrate'], false],
      ['c', ['Thrusting'], true],
    ]);
  });

  it('sends every output a toy has, from its axes, only when it changes', async () => {
    const { driver, bodies, headers } = lovenseFake({
      max: { id: 'max', name: 'max', fullFunctionNames: ['Vibrate', 'Rotate', 'Pump', 'Suction'] },
    });
    await driver.connect(signal());
    expect([...driver.capabilities().axes].sort()).toEqual([
      'stroke',
      'suction',
      'twist',
      'vibrate',
    ]);
    await driver.send('vibrate', 50, signal(), { durationMs: 100 });
    await driver.send('twist', 40, signal(), { durationMs: 100 });
    await driver.send('twist', 60, signal(), { durationMs: 100 });
    await driver.send('suction', 100, signal(), { durationMs: 100 });
    await driver.send('suction', 100, signal(), { durationMs: 100 });
    const functions = bodies.filter((body) => body.command === 'Function');
    expect(functions.map((body) => body.action)).toEqual([
      'Vibrate:10',
      'Vibrate:10,Rotate:0',
      'Vibrate:10,Rotate:10',
      'Vibrate:10,Rotate:10,Pump:3,Suction:20',
    ]);
    expect(functions[0]).toMatchObject({ toy: 'max', timeSec: 0, apiVer: 1 });
    expect(headers.every((header) => header['X-platform'] === 'Velvet')).toBe(true);
    await driver.stop();
    expect(bodies.at(-1)).toMatchObject({ command: 'Function', action: 'Stop' });
  });

  it('drives stroke as Position on Solace Pro and as thrusting elsewhere', async () => {
    const { driver, bodies } = lovenseFake({
      pro: { id: 'pro', name: 'Solace Pro', fullFunctionNames: ['Thrusting'] },
      gravity: { id: 'gravity', name: 'gravity', fullFunctionNames: ['Thrusting', 'Vibrate'] },
    });
    await driver.connect(signal());
    await driver.send('stroke', 0, signal(), { durationMs: 100 });
    await driver.send('stroke', 40, signal(), { durationMs: 100 });
    await driver.send('stroke', 40.2, signal(), { durationMs: 100 });
    expect(bodies.filter((body) => body.command === 'Position')).toEqual([
      { command: 'Position', value: '0', toy: 'pro', apiVer: 1 },
      { command: 'Position', value: '40', toy: 'pro', apiVer: 1 },
    ]);
    const gravity = bodies.filter((body) => body.command === 'Function' && body.toy === 'gravity');
    expect(gravity.at(-1)?.action).toBe('Vibrate:0,Thrusting:0');
    expect(gravity.map((body) => body.action)).toContain('Vibrate:20,Thrusting:20');
    expect(bodies.some((body) => body.command === 'Function' && body.toy === 'pro')).toBe(false);
  });

  it('lets a vibrate script own vibration over stroke speed', async () => {
    const { driver, bodies } = lovenseFake({ lush: { id: 'lush', name: 'lush' } });
    await driver.connect(signal());
    await driver.send('vibrate', 25, signal(), { durationMs: 100 });
    await driver.send('stroke', 0, signal(), { durationMs: 100 });
    await driver.send('stroke', 100, signal(), { durationMs: 100 });
    expect(bodies.filter((body) => body.command === 'Function').map((body) => body.action)).toEqual(
      ['Vibrate:5']
    );
  });

  it('fails to connect when no toy is connected', async () => {
    const fetchImpl = vi.fn(async () =>
      json({ code: 200, data: { toys: '{}' } })
    ) as unknown as typeof fetch;
    const driver = new LovenseDriver(context({ address: 'https://127.0.0.1:30010' }), fetchImpl);
    await expect(driver.connect(new AbortController().signal)).rejects.toThrow();
  });
});
