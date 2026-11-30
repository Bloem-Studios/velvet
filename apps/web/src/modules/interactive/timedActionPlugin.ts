import type { PlaybackTimedActionResource, TimedActionAxis } from '../../platform/velvet/generated';
import type { TimedActionPoint, TimedActionTrack } from './timedActionScripts';

// Script parsing lives apart so pages that only read scripts skip the controller.
export {
  loadTimedActionTracks,
  parseTimedActionPayload,
  selectTimedActionResources,
  timedActionVariantKey,
} from './timedActionScripts';
export type { TimedActionPoint, TimedActionTrack } from './timedActionScripts';

export interface TimedActionDeviceLink {
  url: string;
  csvUrl: string;
  expiresAt: string;
}

// What the app gives a driver. Settings are the driver's own saved fields.
export interface TimedActionDriverContext {
  settings: Readonly<Record<string, string>>;
  mintDeviceLink(
    resource: PlaybackTimedActionResource,
    signal: AbortSignal
  ): Promise<TimedActionDeviceLink>;
}

export interface TimedActionMove {
  // Time until the target position should be reached, already scaled by rate.
  durationMs: number;
}

export interface TimedActionDriver {
  readonly id: string;
  connect(signal: AbortSignal): Promise<void>;
  capabilities(): TimedActionDriverCapabilities;
  // Streamed drivers: the latest position, or the next target with timedMoves.
  send(
    axis: TimedActionAxis,
    position: number,
    signal: AbortSignal,
    move?: TimedActionMove
  ): Promise<void>;
  stop(): Promise<void>;
  disconnect(): Promise<void>;
  // Scheduled drivers: upload the whole (already limited) script, then play it.
  load?(tracks: TimedActionTrack[], signal: AbortSignal): Promise<void>;
  play?(timelineMs: number, rate: number, signal: AbortSignal): Promise<void>;
  resync?(timelineMs: number, rate: number, signal: AbortSignal): Promise<void>;
}

export interface TimedActionDriverCapabilities {
  axes: ReadonlySet<TimedActionAxis>;
  minimumPosition: number;
  maximumPosition: number;
  maximumPositionChangePerSecond: number;
  // 'stream' (default) or 'schedule' (load + play).
  mode?: 'stream' | 'schedule';
  // The driver follows playback rates other than 1x.
  rateScaling?: boolean;
  // Stream sends carry the next target and its duration.
  timedMoves?: boolean;
}

export interface TimedActionSettingField {
  key: string;
  label: () => string;
  kind: 'text' | 'secret' | 'select';
  options?: { value: string; label: () => string }[];
  placeholder?: string;
  help?: () => string;
}

export interface TimedActionPluginDescriptor {
  id: string;
  name: string;
  included: boolean;
  defaultEnabled: boolean;
  // Shown on the connect screen, e.g. that commands pass through a vendor cloud.
  notice?: () => string;
  settings?: TimedActionSettingField[];
  createDriver(context: TimedActionDriverContext): TimedActionDriver;
}

// Drivers must answer each playback command within about a second.
export const ACKNOWLEDGMENT_TIMEOUT_MS = 1_000;
export const SETUP_TIMEOUT_MS = 15_000;
const SCHEDULE_RESYNC_MS = 5_000;

export class TimedActionAcknowledgmentError extends Error {
  constructor() {
    super('The interactive device did not acknowledge a command in time.');
    this.name = 'TimedActionAcknowledgmentError';
  }
}

// Rejects when the operation does not settle in time and aborts its signal.
export const acknowledged = <T>(
  operation: (signal: AbortSignal) => Promise<T>,
  parent: AbortSignal,
  timeoutMs = ACKNOWLEDGMENT_TIMEOUT_MS
): Promise<T> => {
  const abort = new AbortController();
  const onParentAbort = () => abort.abort(parent.reason);
  if (parent.aborted) abort.abort(parent.reason);
  else parent.addEventListener('abort', onParentAbort, { once: true });
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      abort.abort();
      reject(new TimedActionAcknowledgmentError());
    }, timeoutMs);
    operation(abort.signal).then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (error: unknown) => {
        clearTimeout(timer);
        reject(error);
      }
    );
  }).finally(() => parent.removeEventListener('abort', onParentAbort));
};

// Clamps a whole script to the device range and speed, for scheduled drivers.
export const limitTimedActionScript = (
  actions: TimedActionPoint[],
  capabilities: TimedActionDriverCapabilities
): TimedActionPoint[] => {
  const limited: TimedActionPoint[] = [];
  for (const action of actions) {
    let position = Math.min(
      capabilities.maximumPosition,
      Math.max(capabilities.minimumPosition, action.pos)
    );
    const prior = limited[limited.length - 1];
    if (prior) {
      const change = (capabilities.maximumPositionChangePerSecond * (action.at - prior.at)) / 1000;
      position = Math.min(prior.pos + change, Math.max(prior.pos - change, position));
    }
    limited.push({ at: action.at, pos: Math.round(position) });
  }
  return limited;
};

export class TimedActionPlaybackController {
  private indexes = new Map<TimedActionAxis, number>();
  private stopped = false;
  private readonly driver: TimedActionDriver;
  private readonly tracks: TimedActionTrack[];
  private readonly deviceLeadMs: number;
  private generation = 0;
  private operationAbort = new AbortController();
  private operationChain: Promise<void> = Promise.resolve();
  private readonly lastPositions = new Map<TimedActionAxis, { position: number; at: number }>();
  private pendingSyncTime: number | null = null;
  private syncDrain: Promise<void> | null = null;
  private rate = 1;
  private playing = false;
  private lastResyncAt = 0;
  private loaded = false;
  // Set by pause(); only a seek releases it.
  private paused = false;

  constructor(driver: TimedActionDriver, tracks: TimedActionTrack[], deviceLeadMs = 0) {
    this.driver = driver;
    this.tracks = tracks;
    this.deviceLeadMs = deviceLeadMs;
    for (const track of tracks) this.indexes.set(track.axis, 0);
  }

  private get scheduled(): boolean {
    return this.driver.capabilities().mode === 'schedule';
  }

  // True when output is held because the driver cannot follow this rate.
  get heldForRate(): boolean {
    return this.rate !== 1 && !this.driver.capabilities().rateScaling;
  }

  // Uploads the limited script to a scheduled driver once per connection.
  prepare(signal: AbortSignal): Promise<void> {
    if (!this.scheduled || this.loaded) return Promise.resolve();
    const capabilities = this.driver.capabilities();
    const limited = this.tracks
      .filter((track) => capabilities.axes.has(track.axis))
      .map((track) => {
        const actions = limitTimedActionScript(track.actions, capabilities);
        const unchanged = actions.every((action, index) => action.pos === track.actions[index].pos);
        // A device may fetch the server's copy only when the limits changed nothing.
        return { ...track, actions, resource: unchanged ? track.resource : undefined };
      });
    if (!this.driver.load) return Promise.reject(new Error('The driver cannot load scripts.'));
    const load = this.driver.load.bind(this.driver);
    return acknowledged((child) => load(limited, child), signal, SETUP_TIMEOUT_MS).then(() => {
      this.loaded = true;
    });
  }

  setRate(rate: number, mediaTimeSeconds: number): Promise<void> {
    if (!Number.isFinite(rate) || rate <= 0 || rate === this.rate) return Promise.resolve();
    this.rate = rate;
    if (this.heldForRate) return this.pause();
    return this.playing ? this.seek(mediaTimeSeconds) : Promise.resolve();
  }

  private timeline(mediaTimeSeconds: number, track?: TimedActionTrack): number {
    return (
      mediaTimeSeconds * 1000 +
      (track?.offsetMs ?? this.tracks[0]?.offsetMs ?? 0) +
      this.deviceLeadMs
    );
  }

  sync(mediaTimeSeconds: number): Promise<void> {
    if (
      this.stopped ||
      this.paused ||
      this.heldForRate ||
      !Number.isFinite(mediaTimeSeconds) ||
      mediaTimeSeconds < 0
    )
      return Promise.resolve();
    if (this.scheduled) return this.resyncScheduled(mediaTimeSeconds);
    this.pendingSyncTime = mediaTimeSeconds;
    if (this.syncDrain) return this.syncDrain;
    this.syncDrain = this.enqueue(async () => {
      while (this.pendingSyncTime !== null) {
        const latestMediaTime = this.pendingSyncTime;
        this.pendingSyncTime = null;
        const generation = this.generation;
        const signal = this.operationAbort.signal;
        if (this.invalidated(generation, signal)) return;
        const capabilities = this.driver.capabilities();
        for (const track of this.tracks) {
          if (!capabilities.axes.has(track.axis) || this.invalidated(generation, signal)) continue;
          const timelineMS = this.timeline(latestMediaTime, track);
          let index = this.indexes.get(track.axis) ?? 0;
          while (index < track.actions.length && track.actions[index].at <= timelineMS) index++;
          if (index > (this.indexes.get(track.axis) ?? 0)) {
            await this.dispatch(track, index, timelineMS, capabilities, signal);
            if (this.invalidated(generation, signal)) return;
          }
          this.indexes.set(track.axis, index);
        }
      }
    }).finally(() => {
      this.syncDrain = null;
    });
    return this.syncDrain;
  }

  seek(mediaTimeSeconds: number): Promise<void> {
    const { generation, signal } = this.invalidateOperations();
    this.lastPositions.clear();
    this.paused = false;
    if (this.heldForRate) {
      this.playing = false;
      return this.enqueue(() => this.stopDriver(signal));
    }
    this.playing = true;
    return this.enqueue(async () => {
      await this.stopDriver(signal);
      if (this.invalidated(generation, signal)) return;
      if (this.scheduled) {
        const play = this.driver.play?.bind(this.driver);
        if (!play) throw new Error('The driver cannot play scripts.');
        await acknowledged(
          (child) => play(this.timeline(mediaTimeSeconds), this.rate, child),
          signal
        );
        this.lastResyncAt = Date.now();
        return;
      }
      const capabilities = this.driver.capabilities();
      for (const track of this.tracks) {
        const timelineMS = this.timeline(mediaTimeSeconds, track);
        const index = track.actions.findIndex((action) => action.at > timelineMS);
        const nextIndex = index < 0 ? track.actions.length : index;
        this.indexes.set(track.axis, nextIndex);
        if (nextIndex > 0 && capabilities.axes.has(track.axis)) {
          await this.dispatch(track, nextIndex, timelineMS, capabilities, signal);
          if (this.invalidated(generation, signal)) return;
        }
      }
    });
  }

  pause(): Promise<void> {
    const { signal } = this.invalidateOperations();
    this.playing = false;
    this.paused = true;
    this.lastPositions.clear();
    return this.enqueue(() => this.stopDriver(signal));
  }

  stop(): Promise<void> {
    this.stopped = true;
    this.playing = false;
    const { signal } = this.invalidateOperations();
    this.lastPositions.clear();
    return this.enqueue(() => this.stopDriver(signal));
  }

  private stopDriver(signal: AbortSignal): Promise<void> {
    // A stop must go out even after the operation it replaces was canceled.
    const parent = signal.aborted ? new AbortController().signal : signal;
    return acknowledged(() => this.driver.stop(), parent);
  }

  private resyncScheduled(mediaTimeSeconds: number): Promise<void> {
    const resync = this.driver.resync?.bind(this.driver);
    if (!this.playing || !resync || Date.now() - this.lastResyncAt < SCHEDULE_RESYNC_MS) {
      return Promise.resolve();
    }
    this.lastResyncAt = Date.now();
    const generation = this.generation;
    const signal = this.operationAbort.signal;
    return this.enqueue(async () => {
      if (this.invalidated(generation, signal)) return;
      await acknowledged(
        (child) => resync(this.timeline(mediaTimeSeconds), this.rate, child),
        signal
      );
    });
  }

  private async dispatch(
    track: TimedActionTrack,
    index: number,
    timelineMS: number,
    capabilities: TimedActionDriverCapabilities,
    signal: AbortSignal
  ): Promise<void> {
    const send = this.driver.send.bind(this.driver);
    if (capabilities.timedMoves) {
      const next = track.actions[index];
      if (!next) return;
      const durationMs = Math.max(1, (next.at - timelineMS) / this.rate);
      const position = this.limitPosition(track.axis, next.pos, capabilities, durationMs);
      await acknowledged((child) => send(track.axis, position, child, { durationMs }), signal);
      return;
    }
    const position = this.limitPosition(track.axis, track.actions[index - 1].pos, capabilities);
    await acknowledged((child) => send(track.axis, position, child), signal);
  }

  private enqueue(operation: () => Promise<void>): Promise<void> {
    const result = this.operationChain.then(operation, operation);
    this.operationChain = result.catch(() => undefined);
    return result;
  }

  private invalidateOperations(): { generation: number; signal: AbortSignal } {
    this.pendingSyncTime = null;
    this.operationAbort.abort();
    this.operationAbort = new AbortController();
    this.generation += 1;
    return { generation: this.generation, signal: this.operationAbort.signal };
  }

  private invalidated(generation: number, signal: AbortSignal): boolean {
    return this.stopped || signal.aborted || generation !== this.generation;
  }

  private limitPosition(
    axis: TimedActionAxis,
    requested: number,
    capabilities: TimedActionDriverCapabilities,
    moveDurationMs?: number
  ): number {
    let position = Math.min(
      capabilities.maximumPosition,
      Math.max(capabilities.minimumPosition, requested)
    );
    const prior = this.lastPositions.get(axis);
    const dispatchTime = globalThis.performance?.now() ?? Date.now();
    if (prior) {
      const elapsedSeconds =
        moveDurationMs !== undefined
          ? moveDurationMs / 1000
          : Math.max(0, dispatchTime - prior.at) / 1000;
      const maximumChange = capabilities.maximumPositionChangePerSecond * elapsedSeconds;
      position = Math.min(
        prior.position + maximumChange,
        Math.max(prior.position - maximumChange, position)
      );
    }
    this.lastPositions.set(axis, { position, at: dispatchTime });
    return position;
  }
}

class IncludedPreviewDriver implements TimedActionDriver {
  readonly id = 'app.velvet.interactive.preview';

  async connect(signal: AbortSignal): Promise<void> {
    if (signal.aborted) throw new DOMException('Connection canceled.', 'AbortError');
  }

  capabilities(): TimedActionDriverCapabilities {
    return {
      axes: new Set([
        'stroke',
        'surge',
        'sway',
        'twist',
        'roll',
        'pitch',
        'vibrate',
        'valve',
        'suction',
        'lubricate',
      ]),
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: 100,
      rateScaling: true,
    };
  }

  async send(axis: TimedActionAxis, position: number, signal: AbortSignal): Promise<void> {
    if (signal.aborted) throw new DOMException('Command canceled.', 'AbortError');
    window.dispatchEvent(
      new CustomEvent('velvet:interactive-preview', { detail: { axis, position } })
    );
  }

  async stop(): Promise<void> {
    window.dispatchEvent(new CustomEvent('velvet:interactive-preview-stop'));
  }

  async disconnect(): Promise<void> {
    await this.stop();
  }
}

export const previewTimedActionPlugin: TimedActionPluginDescriptor = {
  id: 'app.velvet.interactive.preview',
  name: 'Interactive preview',
  included: true,
  defaultEnabled: false,
  createDriver: () => new IncludedPreviewDriver(),
};

const timedActionPluginRegistry = new Map<string, TimedActionPluginDescriptor>([
  [previewTimedActionPlugin.id, previewTimedActionPlugin],
]);

// Bundled drivers register themselves through registerIncludedTimedActionPlugins.
export const registerIncludedTimedActionPlugin = (plugin: TimedActionPluginDescriptor): void => {
  if (!timedActionPluginRegistry.has(plugin.id)) timedActionPluginRegistry.set(plugin.id, plugin);
};

export const registerTimedActionPlugin = (plugin: TimedActionPluginDescriptor): (() => void) => {
  if (!/^app\.[a-z0-9.-]+$/.test(plugin.id) || timedActionPluginRegistry.has(plugin.id)) {
    throw new Error('Interactive plugin registration is invalid.');
  }
  timedActionPluginRegistry.set(plugin.id, plugin);
  return () => timedActionPluginRegistry.delete(plugin.id);
};

export const listTimedActionPlugins = (): TimedActionPluginDescriptor[] =>
  Array.from(timedActionPluginRegistry.values());

export const TIMED_ACTION_PLUGIN_STORAGE_KEY = 'velvet.interactive.plugin';

export const selectedTimedActionPlugin = (): TimedActionPluginDescriptor | undefined => {
  try {
    const selected = window.localStorage.getItem(TIMED_ACTION_PLUGIN_STORAGE_KEY);
    return selected ? timedActionPluginRegistry.get(selected) : undefined;
  } catch {
    return undefined;
  }
};
