import type { TimedActionAxis } from '../../../platform/velvet/generated';
import type {
  TimedActionDriver,
  TimedActionDriverCapabilities,
  TimedActionDriverContext,
  TimedActionPoint,
  TimedActionTrack,
} from '../timedActionPlugin';

// Handy over Wi-Fi through Handy's cloud, using HSSP. With the user's own Application ID it uses
// API v3 (firmware 4). Without one it uses the legacy API v2, which only firmware 3 supports.
// Specs: https://www.handyfeeling.com/api/handy-rest/v3/docs/spec.yaml and
// https://www.handyfeeling.com/api/handy/v2/docs/spec.yaml
export const HANDY_API = 'https://www.handyfeeling.com/api/handy-rest/v3';
export const HANDY_API_V2 = 'https://www.handyfeeling.com/api/handy/v2';
export const HANDY_HOSTING_UPLOAD = 'https://www.handyfeeling.com/api/hosting/v2/upload';
const HSSP_MODE = 1;
const TIME_SAMPLES = 30;
const TIME_RECHECK_MS = 60 * 60 * 1000;

export const FIRMWARE_4_NEEDS_KEY =
  'Firmware 4 needs a Handy Application ID for now. Add one in Settings.';

export const handyCsv = (actions: TimedActionPoint[]): string =>
  actions.map((action) => `${Math.round(action.at)},${Math.round(action.pos)}`).join('\n') + '\n';

// The server clock offset from averaged round trips, dropping the slowest third.
export const averageClockOffset = (
  samples: { sentAt: number; receivedAt: number; serverTime: number }[]
): number => {
  if (samples.length === 0) throw new Error('No Handy time samples were taken.');
  const sorted = samples
    .map((sample) => ({
      trip: sample.receivedAt - sample.sentAt,
      offset: sample.serverTime + (sample.receivedAt - sample.sentAt) / 2 - sample.receivedAt,
    }))
    .sort((left, right) => left.trip - right.trip);
  const kept = sorted.slice(0, Math.max(1, Math.ceil((sorted.length * 2) / 3)));
  return kept.reduce((sum, sample) => sum + sample.offset, 0) / kept.length;
};

// The major firmware version from /info ("3.1.0-a28b8bb" is 3), or 0 when unreadable.
export const handyFirmwareMajor = (version: unknown): number => {
  const match = typeof version === 'string' ? version.trim().match(/^(\d+)/) : null;
  return match ? Number(match[1]) : 0;
};

const privateSuffixes = ['.localhost', '.local', '.internal', '.lan', '.home.arpa'];

// True for an https URL on a public host. Handy's v3 servers fetch scripts themselves.
export const publicHttpsUrl = (value: string): boolean => {
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return false;
  }
  const host = url.hostname.toLowerCase().replace(/^\[|\]$/g, '');
  if (url.protocol !== 'https:') return false;
  if (host.includes(':')) return !/^(::1?$|f[cd]|fe[89ab])/.test(host);
  if (!host.includes('.') || privateSuffixes.some((suffix) => host.endsWith(suffix))) return false;
  const ipv4 = host.match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)$/);
  if (!ipv4) return true;
  const [a, b] = [Number(ipv4[1]), Number(ipv4[2])];
  return !(
    a === 0 ||
    a === 10 ||
    a === 127 ||
    (a === 100 && b >= 64 && b <= 127) ||
    (a === 169 && b === 254) ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168)
  );
};

interface HandyEnvelope {
  result?: unknown;
  error?: { message?: string } | string;
  server_time?: number;
  serverTime?: number;
  fwVersion?: unknown;
}

export class HandyDriver implements TimedActionDriver {
  readonly id = 'app.velvet.interactive.handy';
  private offset = 0;
  private syncedAt = 0;
  private resampling: Promise<void> | null = null;
  private readonly key: string;
  private readonly applicationId: string;
  private readonly delivery: 'link' | 'upload';
  private readonly context: TimedActionDriverContext;
  private readonly fetchImpl: typeof fetch;
  private readonly now: () => number;
  // v3 with an Application ID; the legacy v2 (firmware 3) without one.
  readonly api: 'v2' | 'v3';

  constructor(
    context: TimedActionDriverContext,
    fetchImpl: typeof fetch = (...args) => fetch(...args),
    now: () => number = Date.now
  ) {
    this.context = context;
    this.key = (context.settings.connectionKey ?? '').trim();
    this.applicationId = (context.settings.applicationId ?? '').trim();
    this.delivery = context.settings.delivery === 'link' ? 'link' : 'upload';
    this.api = this.applicationId ? 'v3' : 'v2';
    this.fetchImpl = fetchImpl;
    this.now = now;
  }

  capabilities(): TimedActionDriverCapabilities {
    return {
      axes: new Set<TimedActionAxis>(['stroke']),
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: 500,
      mode: 'schedule',
      // v2 HSSP has no playback rate.
      rateScaling: this.api === 'v3',
    };
  }

  async connect(signal: AbortSignal): Promise<void> {
    if (this.key.length < 5) throw new Error('Enter the Handy connection key in Settings.');
    const info = (await this.request('GET', '/info', undefined, signal)) as HandyEnvelope | null;
    if (!info || typeof info !== 'object') throw new Error('The Handy did not answer.');
    if (this.api === 'v2') {
      const major = handyFirmwareMajor(info.fwVersion);
      if (major >= 4) throw new Error(FIRMWARE_4_NEEDS_KEY);
      if (major !== 3) throw new Error('Update the Handy to firmware 3 or later.');
    }
    await this.sampleClock(signal);
  }

  async load(tracks: TimedActionTrack[], signal: AbortSignal): Promise<void> {
    const track = tracks.find((item) => item.axis === 'stroke');
    if (!track) throw new Error('The Handy plays stroke scripts only.');
    const url = (await this.linkUrl(track, signal)) ?? (await this.upload(track.actions, signal));
    await this.request('PUT', this.api === 'v2' ? '/mode' : '/mode2', { mode: HSSP_MODE }, signal);
    await this.request('PUT', '/hssp/setup', { url }, signal);
  }

  async play(timelineMs: number, rate: number, signal: AbortSignal): Promise<void> {
    this.recheckClock();
    const start = Math.max(0, Math.round(timelineMs));
    const body =
      this.api === 'v2'
        ? { estimatedServerTime: this.serverTime(), startTime: start }
        : { start_time: start, server_time: this.serverTime(), playback_rate: rate, loop: false };
    await this.request('PUT', '/hssp/play', body, signal);
  }

  async resync(timelineMs: number, _rate: number, signal: AbortSignal): Promise<void> {
    this.recheckClock();
    // v2 has no synctime; the device keeps its own clock sync.
    if (this.api === 'v2') return;
    await this.request(
      'PUT',
      '/hssp/synctime',
      {
        current_time: Math.max(0, Math.round(timelineMs)),
        server_time: this.serverTime(),
        filter: 0.5,
      },
      signal
    );
  }

  async send(): Promise<void> {
    // Scheduled playback; positions are never streamed.
  }

  async stop(): Promise<void> {
    await this.request('PUT', '/hssp/stop', undefined, new AbortController().signal);
  }

  async disconnect(): Promise<void> {
    this.syncedAt = 0;
  }

  // The device link, when chosen and usable. On v3 Handy's servers fetch it, so it needs a public
  // HTTPS address; on v2 the device fetches it. Otherwise the driver uploads instead.
  private async linkUrl(track: TimedActionTrack, signal: AbortSignal): Promise<string | null> {
    if (this.delivery !== 'link' || !track.resource) return null;
    try {
      const { csvUrl } = await this.context.mintDeviceLink(track.resource, signal);
      return this.api === 'v3' && !publicHttpsUrl(csvUrl) ? null : csvUrl;
    } catch (error) {
      if (signal.aborted) throw error;
      return null;
    }
  }

  private serverTime(): number {
    return Math.round(this.now() + this.offset);
  }

  private recheckClock(): void {
    if (this.resampling || this.now() - this.syncedAt < TIME_RECHECK_MS) return;
    this.resampling = this.sampleClock(new AbortController().signal)
      .catch(() => undefined)
      .finally(() => {
        this.resampling = null;
      });
  }

  private async sampleClock(signal: AbortSignal): Promise<void> {
    const samples: { sentAt: number; receivedAt: number; serverTime: number }[] = [];
    for (let index = 0; index < TIME_SAMPLES; index++) {
      const sentAt = this.now();
      const body = (await this.request(
        'GET',
        '/servertime',
        undefined,
        signal,
        true
      )) as HandyEnvelope;
      const receivedAt = this.now();
      const serverTime =
        body.serverTime ??
        body.server_time ??
        (body.result as { server_time?: number } | undefined)?.server_time;
      if (typeof serverTime === 'number' && Number.isFinite(serverTime)) {
        samples.push({ sentAt, receivedAt, serverTime });
      }
    }
    this.offset = averageClockOffset(samples);
    this.syncedAt = this.now();
  }

  private async upload(actions: TimedActionPoint[], signal: AbortSignal): Promise<string> {
    const form = new FormData();
    form.append('file', new Blob([handyCsv(actions)], { type: 'text/csv' }), 'script.csv');
    const response = await this.fetchImpl(HANDY_HOSTING_UPLOAD, {
      method: 'POST',
      body: form,
      signal,
      credentials: 'omit',
    });
    const body = (await response.json().catch(() => ({}))) as { url?: unknown };
    if (!response.ok || typeof body.url !== 'string' || !body.url.startsWith('https://')) {
      throw new Error('The script could not be uploaded to Handy.');
    }
    return body.url;
  }

  private async request(
    method: string,
    path: string,
    body: Record<string, unknown> | undefined,
    signal: AbortSignal,
    raw = false
  ): Promise<unknown> {
    const headers: Record<string, string> = {
      Accept: 'application/json',
      'X-Connection-Key': this.key,
    };
    if (this.api === 'v3') headers['X-Api-Key'] = this.applicationId;
    if (body) headers['Content-Type'] = 'application/json';
    const base = this.api === 'v2' ? HANDY_API_V2 : HANDY_API;
    const response = await this.fetchImpl(`${base}${path}`, {
      method,
      headers,
      body: body ? JSON.stringify(body) : undefined,
      signal,
      credentials: 'omit',
    });
    const envelope = (await response.json().catch(() => ({}))) as HandyEnvelope;
    if (!response.ok || envelope.error) {
      throw new Error(`Handy ${method} ${path} failed.`);
    }
    // v2 answers at the top level; v3 wraps the answer in result.
    return raw || this.api === 'v2' ? envelope : envelope.result;
  }
}
