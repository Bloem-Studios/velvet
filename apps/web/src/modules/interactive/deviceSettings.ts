import type {
  TimedActionDriver,
  TimedActionDriverCapabilities,
  TimedActionPluginDescriptor,
} from './timedActionPlugin';

// Device settings stay in this browser. Core never sees them.
export interface TimedActionDeviceTuning {
  latencyMs: number;
  minimumPosition?: number;
  maximumPosition?: number;
  maximumSpeed?: number;
}

export const LATENCY_LIMIT_MS = 500;
const settingsKey = (pluginId: string) => `velvet.interactive.driver.${pluginId}`;
const tuningKey = (pluginId: string) => `velvet.interactive.tuning.${pluginId}`;

const readJSON = (key: string): unknown => {
  try {
    const raw = window.localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as unknown) : undefined;
  } catch {
    return undefined;
  }
};

const writeJSON = (key: string, value: unknown): boolean => {
  try {
    window.localStorage.setItem(key, JSON.stringify(value));
    return true;
  } catch {
    return false;
  }
};

export const readDriverSettings = (plugin: TimedActionPluginDescriptor): Record<string, string> => {
  const stored = readJSON(settingsKey(plugin.id));
  const result: Record<string, string> = {};
  if (!stored || typeof stored !== 'object') return result;
  for (const field of plugin.settings ?? []) {
    const value = (stored as Record<string, unknown>)[field.key];
    if (typeof value === 'string' && value.length <= 512) result[field.key] = value;
  }
  return result;
};

export const writeDriverSettings = (pluginId: string, settings: Record<string, string>): boolean =>
  writeJSON(settingsKey(pluginId), settings);

const finite = (value: unknown, minimum: number, maximum: number): number | undefined =>
  typeof value === 'number' && Number.isFinite(value)
    ? Math.min(maximum, Math.max(minimum, value))
    : undefined;

export const readDeviceTuning = (pluginId: string): TimedActionDeviceTuning => {
  const stored = readJSON(tuningKey(pluginId));
  const source = stored && typeof stored === 'object' ? (stored as Record<string, unknown>) : {};
  return {
    latencyMs: Math.round(finite(source.latencyMs, -LATENCY_LIMIT_MS, LATENCY_LIMIT_MS) ?? 0),
    minimumPosition: finite(source.minimumPosition, 0, 100),
    maximumPosition: finite(source.maximumPosition, 0, 100),
    maximumSpeed: finite(source.maximumSpeed, 1, 1000),
  };
};

export const writeDeviceTuning = (pluginId: string, tuning: TimedActionDeviceTuning): boolean =>
  writeJSON(tuningKey(pluginId), tuning);

// User limits only ever narrow what the driver declares.
export const tightenCapabilities = (
  capabilities: TimedActionDriverCapabilities,
  tuning: TimedActionDeviceTuning
): TimedActionDriverCapabilities => {
  const minimumPosition = Math.max(
    capabilities.minimumPosition,
    tuning.minimumPosition ?? capabilities.minimumPosition
  );
  const maximumPosition = Math.max(
    minimumPosition,
    Math.min(capabilities.maximumPosition, tuning.maximumPosition ?? capabilities.maximumPosition)
  );
  return {
    ...capabilities,
    minimumPosition,
    maximumPosition,
    maximumPositionChangePerSecond: Math.min(
      capabilities.maximumPositionChangePerSecond,
      tuning.maximumSpeed ?? capabilities.maximumPositionChangePerSecond
    ),
  };
};

// Wraps a driver so the controller sees the tightened limits.
export const withDeviceTuning = (
  driver: TimedActionDriver,
  tuning: TimedActionDeviceTuning
): TimedActionDriver => ({
  id: driver.id,
  connect: (signal) => driver.connect(signal),
  capabilities: () => tightenCapabilities(driver.capabilities(), tuning),
  send: (...args) => driver.send(...args),
  stop: () => driver.stop(),
  disconnect: () => driver.disconnect(),
  load: driver.load?.bind(driver),
  play: driver.play?.bind(driver),
  resync: driver.resync?.bind(driver),
});
