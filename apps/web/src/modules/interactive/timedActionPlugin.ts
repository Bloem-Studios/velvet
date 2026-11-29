import type { PlaybackTimedActionResource, TimedActionAxis } from '../../platform/velvet/generated';

export interface TimedActionPoint {
  at: number;
  pos: number;
}

export interface TimedActionTrack {
  axis: TimedActionAxis;
  offsetMs: number;
  actions: TimedActionPoint[];
}

export interface TimedActionDriver {
  readonly id: string;
  connect(signal: AbortSignal): Promise<void>;
  capabilities(): TimedActionDriverCapabilities;
  send(axis: TimedActionAxis, position: number, signal: AbortSignal): Promise<void>;
  stop(): Promise<void>;
  disconnect(): Promise<void>;
}

export interface TimedActionDriverCapabilities {
  axes: ReadonlySet<TimedActionAxis>;
  minimumPosition: number;
  maximumPosition: number;
  maximumPositionChangePerSecond: number;
}

export interface TimedActionPluginDescriptor {
  id: string;
  name: string;
  included: boolean;
  defaultEnabled: boolean;
  createDriver(): TimedActionDriver;
}

const MAX_ACTIONS = 200_000;
const MAX_BYTES = 8 << 20;

const isPoint = (value: unknown): value is TimedActionPoint => {
  if (!value || typeof value !== 'object') return false;
  const point = value as { at?: unknown; pos?: unknown };
  return (
    Number.isSafeInteger(point.at) &&
    Number(point.at) >= 0 &&
    Number.isInteger(point.pos) &&
    Number(point.pos) >= 0 &&
    Number(point.pos) <= 100
  );
};

export const parseTimedActionPayload = (payload: unknown): TimedActionPoint[] => {
  if (!payload || typeof payload !== 'object') throw new Error('Interactive actions are invalid.');
  const actions = (payload as { actions?: unknown }).actions;
  if (!Array.isArray(actions) || actions.length === 0 || actions.length > MAX_ACTIONS) {
    throw new Error('Interactive actions are outside the supported bounds.');
  }
  if (!actions.every(isPoint)) throw new Error('Interactive actions contain an invalid command.');
  return actions.slice().sort((left, right) => left.at - right.at);
};

export const loadTimedActionTracks = async (
  resources: PlaybackTimedActionResource[],
  signal: AbortSignal,
  fetchImpl: typeof fetch = fetch
): Promise<TimedActionTrack[]> => {
  const tracks: TimedActionTrack[] = [];
  for (const resource of resources) {
    const response = await fetchImpl(resource.url, {
      credentials: 'include',
      headers: { Accept: resource.contentType },
      signal,
    });
    const declaredSize = Number(response.headers.get('content-length'));
    if (!response.ok || (Number.isFinite(declaredSize) && declaredSize > MAX_BYTES)) {
      throw new Error('Interactive actions could not be loaded.');
    }
    const text = await response.text();
    if (new TextEncoder().encode(text).byteLength > MAX_BYTES) {
      throw new Error('Interactive actions are outside the supported bounds.');
    }
    tracks.push({
      axis: resource.axis,
      offsetMs: resource.bindingOffsetMs,
      actions: parseTimedActionPayload(JSON.parse(text)),
    });
  }
  return tracks;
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

  constructor(driver: TimedActionDriver, tracks: TimedActionTrack[], deviceLeadMs = 0) {
    this.driver = driver;
    this.tracks = tracks;
    this.deviceLeadMs = deviceLeadMs;
    for (const track of tracks) this.indexes.set(track.axis, 0);
  }

  sync(mediaTimeSeconds: number): Promise<void> {
    if (this.stopped || !Number.isFinite(mediaTimeSeconds) || mediaTimeSeconds < 0)
      return Promise.resolve();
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
          const timelineMS = latestMediaTime * 1000 + track.offsetMs + this.deviceLeadMs;
          let index = this.indexes.get(track.axis) ?? 0;
          while (index < track.actions.length && track.actions[index].at <= timelineMS) index++;
          if (index > (this.indexes.get(track.axis) ?? 0)) {
            const position = this.limitPosition(
              track.axis,
              track.actions[index - 1].pos,
              capabilities
            );
            await this.driver.send(track.axis, position, signal);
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
    return this.enqueue(async () => {
      await this.driver.stop();
      if (this.invalidated(generation, signal)) return;
      const capabilities = this.driver.capabilities();
      for (const track of this.tracks) {
        const timelineMS = mediaTimeSeconds * 1000 + track.offsetMs + this.deviceLeadMs;
        const index = track.actions.findIndex((action) => action.at > timelineMS);
        const nextIndex = index < 0 ? track.actions.length : index;
        this.indexes.set(track.axis, nextIndex);
        if (nextIndex > 0 && capabilities.axes.has(track.axis)) {
          const position = this.limitPosition(
            track.axis,
            track.actions[nextIndex - 1].pos,
            capabilities
          );
          await this.driver.send(track.axis, position, signal);
          if (this.invalidated(generation, signal)) return;
        }
      }
    });
  }

  pause(): Promise<void> {
    this.invalidateOperations();
    this.lastPositions.clear();
    return this.enqueue(() => this.driver.stop());
  }

  stop(): Promise<void> {
    this.stopped = true;
    this.invalidateOperations();
    this.lastPositions.clear();
    return this.enqueue(() => this.driver.stop());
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
    capabilities: TimedActionDriverCapabilities
  ): number {
    let position = Math.min(
      capabilities.maximumPosition,
      Math.max(capabilities.minimumPosition, requested)
    );
    const prior = this.lastPositions.get(axis);
    const dispatchTime = globalThis.performance?.now() ?? Date.now();
    if (prior) {
      const elapsedSeconds = Math.max(0, dispatchTime - prior.at) / 1000;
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
    if (signal.aborted) throw new DOMException('Connection cancelled.', 'AbortError');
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
    };
  }

  async send(axis: TimedActionAxis, position: number, signal: AbortSignal): Promise<void> {
    if (signal.aborted) throw new DOMException('Command cancelled.', 'AbortError');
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

export const includedTimedActionPlugins: TimedActionPluginDescriptor[] = [
  {
    id: 'app.velvet.interactive.preview',
    name: 'Interactive preview',
    included: true,
    defaultEnabled: false,
    createDriver: () => new IncludedPreviewDriver(),
  },
];

const timedActionPluginRegistry = new Map(
  includedTimedActionPlugins.map((plugin) => [plugin.id, plugin])
);

export const registerTimedActionPlugin = (plugin: TimedActionPluginDescriptor): (() => void) => {
  if (!/^app\.[a-z0-9.-]+$/.test(plugin.id) || timedActionPluginRegistry.has(plugin.id)) {
    throw new Error('Interactive plugin registration is invalid.');
  }
  timedActionPluginRegistry.set(plugin.id, plugin);
  return () => timedActionPluginRegistry.delete(plugin.id);
};

export const listTimedActionPlugins = (): TimedActionPluginDescriptor[] =>
  Array.from(timedActionPluginRegistry.values());

export const selectedTimedActionPlugin = (): TimedActionPluginDescriptor | undefined => {
  try {
    const selected = window.localStorage.getItem('velvet.interactive.plugin');
    return selected ? timedActionPluginRegistry.get(selected) : undefined;
  } catch {
    return undefined;
  }
};
