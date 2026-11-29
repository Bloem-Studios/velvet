import type { TimedActionAxis } from '../../../platform/velvet/generated';
import type {
  TimedActionDriver,
  TimedActionDriverCapabilities,
  TimedActionDriverContext,
  TimedActionMove,
} from '../timedActionPlugin';

// The Lovense local API (Lovense Remote's Game Mode), with no developer token.

// Function outputs and their top level, as the local API defines them.
export const LOVENSE_LEVELS = {
  Vibrate: 20,
  Rotate: 20,
  Pump: 3,
  Thrusting: 20,
  Fingering: 20,
  Suction: 20,
  Depth: 3,
  Oscillate: 20,
} as const;
export type LovenseFunction = keyof typeof LOVENSE_LEVELS;

const SHORT_NAMES: Record<string, LovenseFunction> = {
  v: 'Vibrate',
  r: 'Rotate',
  p: 'Pump',
  t: 'Thrusting',
  f: 'Fingering',
  s: 'Suction',
  d: 'Depth',
  o: 'Oscillate',
};

// Speed (position units per second) that maps to the top level.
const FULL_SPEED = 400;

// Which outputs each script axis drives. A level axis maps its position; a speed axis maps how
// fast it moves. Stroke goes to Position on position toys (Solace Pro) instead.
export const LOVENSE_AXIS_OUTPUTS: Partial<
  Record<TimedActionAxis, { kind: 'level' | 'speed'; outputs: LovenseFunction[] }>
> = {
  vibrate: { kind: 'level', outputs: ['Vibrate', 'Oscillate'] },
  stroke: { kind: 'speed', outputs: ['Thrusting', 'Fingering', 'Vibrate'] },
  twist: { kind: 'speed', outputs: ['Rotate'] },
  suction: { kind: 'level', outputs: ['Suction', 'Pump'] },
  surge: { kind: 'level', outputs: ['Depth'] },
};

export interface LovenseToy {
  id: string;
  functions: Set<LovenseFunction>;
  position: boolean;
}

export const lovenseCommandUrl = (value: string | undefined): string => {
  const address = (value ?? '').trim().replace(/\/+$/, '');
  if (!address) throw new Error('Enter the Lovense Connect address in Settings.');
  const parsed = new URL(address);
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    throw new Error('The Lovense address must start with https:// or http://.');
  }
  return `${parsed.origin}/command`;
};

// A strength from 0 to 1 for one axis value.
export const lovenseStrength = (
  kind: 'level' | 'speed',
  position: number,
  previous: number,
  durationMs: number
): number => {
  const strength =
    kind === 'level'
      ? position / 100
      : (Math.abs(position - previous) * 1000) / Math.max(1, durationMs) / FULL_SPEED;
  return Math.min(1, Math.max(0, strength));
};

const names = (value: unknown): string[] =>
  Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : [];

// Reads GetToys. Older apps send toys as a JSON string and no function lists (vibrate only).
export const parseLovenseToys = (value: unknown): LovenseToy[] => {
  let toys = value;
  if (typeof toys === 'string') {
    try {
      toys = JSON.parse(toys) as unknown;
    } catch {
      return [];
    }
  }
  if (!toys || typeof toys !== 'object') return [];
  const result: LovenseToy[] = [];
  for (const [key, raw] of Object.entries(toys as Record<string, unknown>)) {
    const toy = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
    const id = typeof toy.id === 'string' && toy.id ? toy.id : key;
    const functions = new Set<LovenseFunction>();
    for (const name of names(toy.fullFunctionNames)) {
      if (name in LOVENSE_LEVELS) functions.add(name as LovenseFunction);
    }
    for (const name of names(toy.shortFunctionNames)) {
      const full = SHORT_NAMES[name.toLowerCase()];
      if (full) functions.add(full);
    }
    const name = typeof toy.name === 'string' ? toy.name : '';
    const position =
      names(toy.fullFunctionNames).includes('Position') || /solace[\s_-]*pro/i.test(name);
    if (functions.size === 0 && !position) functions.add('Vibrate');
    result.push({ id, functions, position });
  }
  return result;
};

interface LovenseResponse {
  code?: number;
  data?: { toys?: unknown } & Record<string, unknown>;
}

export class LovenseDriver implements TimedActionDriver {
  readonly id = 'app.velvet.interactive.lovense';
  private readonly address: string;
  private readonly fetchImpl: typeof fetch;
  private toys: LovenseToy[] = [];
  private lastPosition = new Map<TimedActionAxis, number>();
  // Strength per axis, then per output the toy last received.
  private strengths = new Map<TimedActionAxis, number>();
  private sentActions = new Map<string, string>();
  private sentPositions = new Map<string, number>();

  constructor(
    context: TimedActionDriverContext,
    fetchImpl: typeof fetch = (...args) => fetch(...args)
  ) {
    this.address = context.settings.address ?? '';
    this.fetchImpl = fetchImpl;
  }

  capabilities(): TimedActionDriverCapabilities {
    const axes = new Set<TimedActionAxis>();
    for (const toy of this.toys) {
      if (toy.position) axes.add('stroke');
      for (const [axis, mapping] of Object.entries(LOVENSE_AXIS_OUTPUTS)) {
        if (mapping.outputs.some((output) => toy.functions.has(output))) {
          axes.add(axis as TimedActionAxis);
        }
      }
    }
    return {
      axes: this.toys.length > 0 ? axes : new Set<TimedActionAxis>(['vibrate', 'stroke']),
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: 500,
      rateScaling: true,
      timedMoves: true,
    };
  }

  async connect(signal: AbortSignal): Promise<void> {
    const response = await this.command({ command: 'GetToys' }, signal);
    this.toys = parseLovenseToys(response.data?.toys);
    if (this.toys.length === 0) throw new Error('No Lovense toy is connected.');
  }

  async send(
    axis: TimedActionAxis,
    position: number,
    signal: AbortSignal,
    move?: TimedActionMove
  ): Promise<void> {
    const previous = this.lastPosition.get(axis) ?? position;
    this.lastPosition.set(axis, position);
    const mapping = LOVENSE_AXIS_OUTPUTS[axis];
    if (mapping) {
      this.strengths.set(
        axis,
        lovenseStrength(mapping.kind, position, previous, move?.durationMs ?? 100)
      );
    }
    for (const toy of this.toys) {
      if (axis === 'stroke' && toy.position) {
        await this.sendPosition(toy, position, signal);
      } else if (mapping) {
        await this.sendFunctions(toy, signal);
      }
    }
  }

  async stop(): Promise<void> {
    this.lastPosition.clear();
    this.strengths.clear();
    this.sentActions.clear();
    this.sentPositions.clear();
    await this.command(
      { command: 'Function', action: 'Stop', timeSec: 0, apiVer: 1 },
      new AbortController().signal
    );
  }

  async disconnect(): Promise<void> {
    this.sentActions.clear();
    this.sentPositions.clear();
  }

  // The level each output of this toy gets: the strongest axis that drives it.
  levels(toy: LovenseToy): Map<LovenseFunction, number> {
    const levels = new Map<LovenseFunction, number>();
    for (const [axis, mapping] of Object.entries(LOVENSE_AXIS_OUTPUTS)) {
      const strength = this.strengths.get(axis as TimedActionAxis);
      if (strength === undefined) continue;
      // A position toy plays stroke as Position, and vibration from stroke speed only
      // stands in when no vibrate script plays.
      if (axis === 'stroke' && toy.position) continue;
      for (const output of mapping.outputs) {
        if (!toy.functions.has(output)) continue;
        if (axis === 'stroke' && output === 'Vibrate' && this.strengths.has('vibrate')) continue;
        const level = Math.round(strength * LOVENSE_LEVELS[output]);
        levels.set(output, Math.max(levels.get(output) ?? 0, level));
      }
    }
    return levels;
  }

  private async sendFunctions(toy: LovenseToy, signal: AbortSignal): Promise<void> {
    const levels = this.levels(toy);
    if (levels.size === 0) return;
    // Outputs in the API's own order, so equal levels give equal actions.
    const action = (Object.keys(LOVENSE_LEVELS) as LovenseFunction[])
      .filter((output) => levels.has(output))
      .map((output) => `${output}:${levels.get(output)}`)
      .join(',');
    if (this.sentActions.get(toy.id) === action) return;
    this.sentActions.set(toy.id, action);
    await this.command({ command: 'Function', action, timeSec: 0, toy: toy.id, apiVer: 1 }, signal);
  }

  private async sendPosition(toy: LovenseToy, position: number, signal: AbortSignal) {
    const value = Math.round(Math.min(100, Math.max(0, position)));
    if (this.sentPositions.get(toy.id) === value) return;
    this.sentPositions.set(toy.id, value);
    await this.command(
      { command: 'Position', value: String(value), toy: toy.id, apiVer: 1 },
      signal
    );
  }

  private async command(
    body: Record<string, unknown>,
    signal: AbortSignal
  ): Promise<LovenseResponse> {
    const response = await this.fetchImpl(lovenseCommandUrl(this.address), {
      method: 'POST',
      // Lovense Remote shows X-platform to the user.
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
