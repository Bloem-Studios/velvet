import type { TimedActionAxis } from '../../../platform/velvet/generated';
import type {
  TimedActionDriver,
  TimedActionDriverCapabilities,
  TimedActionDriverContext,
  TimedActionMove,
} from '../timedActionPlugin';

// The Lovense Connect local API served by the Lovense Remote or Connect app.
const MAX_LEVEL = 20;
// Stroke speed (position units per second) that maps to full vibration.
const FULL_VIBRATION_SPEED = 400;

export const lovenseCommandUrl = (value: string | undefined): string => {
  const address = (value ?? '').trim().replace(/\/+$/, '');
  if (!address) throw new Error('Enter the Lovense Connect address in Settings.');
  const parsed = new URL(address);
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    throw new Error('The Lovense address must start with https:// or http://.');
  }
  return `${parsed.origin}/command`;
};

export const lovenseLevel = (
  axis: TimedActionAxis,
  position: number,
  previous: number,
  durationMs: number
): number => {
  const strength =
    axis === 'vibrate'
      ? position / 100
      : (Math.abs(position - previous) * 1000) / Math.max(1, durationMs) / FULL_VIBRATION_SPEED;
  return Math.round(Math.min(1, Math.max(0, strength)) * MAX_LEVEL);
};

interface LovenseResponse {
  code?: number;
  data?: { toys?: unknown } & Record<string, unknown>;
}

export class LovenseDriver implements TimedActionDriver {
  readonly id = 'app.velvet.interactive.lovense';
  private readonly address: string;
  private readonly fetchImpl: typeof fetch;
  private lastPosition = new Map<TimedActionAxis, number>();
  private lastLevel = -1;

  constructor(
    context: TimedActionDriverContext,
    fetchImpl: typeof fetch = (...args) => fetch(...args)
  ) {
    this.address = context.settings.address ?? '';
    this.fetchImpl = fetchImpl;
  }

  capabilities(): TimedActionDriverCapabilities {
    return {
      axes: new Set<TimedActionAxis>(['vibrate', 'stroke']),
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: 500,
      rateScaling: true,
      timedMoves: true,
    };
  }

  async connect(signal: AbortSignal): Promise<void> {
    const response = await this.command({ command: 'GetToys' }, signal);
    let toys = response.data?.toys;
    if (typeof toys === 'string') {
      try {
        toys = JSON.parse(toys) as unknown;
      } catch {
        toys = undefined;
      }
    }
    if (!toys || typeof toys !== 'object' || Object.keys(toys).length === 0) {
      throw new Error('No Lovense toy is connected.');
    }
  }

  async send(
    axis: TimedActionAxis,
    position: number,
    signal: AbortSignal,
    move?: TimedActionMove
  ): Promise<void> {
    const previous = this.lastPosition.get(axis) ?? position;
    this.lastPosition.set(axis, position);
    const level = lovenseLevel(axis, position, previous, move?.durationMs ?? 100);
    if (level === this.lastLevel) return;
    this.lastLevel = level;
    await this.command(
      { command: 'Function', action: `Vibrate:${level}`, timeSec: 0, apiVer: 1 },
      signal
    );
  }

  async stop(): Promise<void> {
    this.lastPosition.clear();
    this.lastLevel = 0;
    await this.command(
      { command: 'Function', action: 'Stop', timeSec: 0, apiVer: 1 },
      new AbortController().signal
    );
  }

  async disconnect(): Promise<void> {
    this.lastLevel = -1;
  }

  private async command(
    body: Record<string, unknown>,
    signal: AbortSignal
  ): Promise<LovenseResponse> {
    const response = await this.fetchImpl(lovenseCommandUrl(this.address), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-platform': 'Velvet' },
      body: JSON.stringify(body),
      signal,
      credentials: 'omit',
    });
    const result = (await response.json().catch(() => ({}))) as LovenseResponse;
    if (!response.ok || result.code !== 200) throw new Error('Lovense rejected a command.');
    return result;
  }
}
