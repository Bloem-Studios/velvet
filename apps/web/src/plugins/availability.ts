export type PluginRuntimeState = 'active' | 'degraded' | 'disabled' | 'unavailable';
export type PluginStatus = 'active' | 'unavailable';
export type ModuleStatus = 'active' | 'disabled' | 'unavailable';
export type ModuleProvider = 'plugin';

export interface PluginAvailabilityEntry {
  id: string;
  name: string;
  version?: string;
  status: PluginStatus;
  modules: string[];
  error?: {
    code: string;
    message: string;
  };
}

export interface ModuleAvailabilityEntry {
  status: ModuleStatus;
  provider: ModuleProvider;
  pluginId?: string;
  clientEntry?: string;
}

export interface PluginAvailability {
  enabled: boolean;
  state: PluginRuntimeState;
  plugins: PluginAvailabilityEntry[];
  modules: {
    userData: ModuleAvailabilityEntry;
  };
}

const FALLBACK_AVAILABILITY: PluginAvailability = {
  enabled: false,
  state: 'unavailable',
  plugins: [],
  modules: {
    userData: {
      status: 'unavailable',
      provider: 'plugin',
    },
  },
};

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null;

const isStringArray = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((entry) => typeof entry === 'string');

const parsePlugin = (value: unknown): PluginAvailabilityEntry | null => {
  if (
    !isRecord(value) ||
    typeof value.id !== 'string' ||
    typeof value.name !== 'string' ||
    (value.status !== 'active' && value.status !== 'unavailable') ||
    !isStringArray(value.modules)
  ) {
    return null;
  }

  const plugin: PluginAvailabilityEntry = {
    id: value.id,
    name: value.name,
    status: value.status,
    modules: value.modules,
  };

  if (typeof value.version === 'string') plugin.version = value.version;
  if (
    isRecord(value.error) &&
    typeof value.error.code === 'string' &&
    typeof value.error.message === 'string'
  ) {
    plugin.error = { code: value.error.code, message: value.error.message };
  }

  return plugin;
};

const parseUserDataModule = (value: unknown): ModuleAvailabilityEntry | null => {
  if (
    !isRecord(value) ||
    (value.status !== 'active' && value.status !== 'disabled' && value.status !== 'unavailable') ||
    value.provider !== 'plugin'
  ) {
    return null;
  }

  return {
    status: value.status,
    provider: value.provider,
    ...(typeof value.pluginId === 'string' ? { pluginId: value.pluginId } : {}),
    ...(typeof value.clientEntry === 'string' && value.clientEntry.startsWith('/api/plugins/')
      ? { clientEntry: value.clientEntry }
      : {}),
  };
};

export const parsePluginAvailability = (value: unknown): PluginAvailability => {
  if (
    !isRecord(value) ||
    typeof value.enabled !== 'boolean' ||
    !['active', 'degraded', 'disabled', 'unavailable'].includes(String(value.state)) ||
    !Array.isArray(value.plugins) ||
    !isRecord(value.modules)
  ) {
    return FALLBACK_AVAILABILITY;
  }

  const plugins = value.plugins.map(parsePlugin);
  const userData = parseUserDataModule(value.modules.userData);
  if (plugins.some((plugin) => plugin === null) || !userData) {
    return FALLBACK_AVAILABILITY;
  }

  return {
    enabled: value.enabled,
    state: value.state as PluginRuntimeState,
    plugins: plugins as PluginAvailabilityEntry[],
    modules: { userData },
  };
};

export const fetchPluginAvailability = async (): Promise<PluginAvailability> => {
  const response = await fetch('/api/plugins');
  if (!response.ok) {
    throw new Error(`Plugin availability request failed: ${response.status}`);
  }

  return parsePluginAvailability(await response.json());
};

export const markPluginClientUnavailable = (
  availability: PluginAvailability,
  pluginId: string
): PluginAvailability => ({
  ...availability,
  state: 'degraded',
  plugins: availability.plugins.map((plugin) =>
    plugin.id === pluginId
      ? {
          ...plugin,
          status: 'unavailable',
          modules: [],
          error: {
            code: 'PLUGIN_CLIENT_ACTIVATION_FAILED',
            message: 'Plugin browser client could not be activated',
          },
        }
      : plugin
  ),
  modules: {
    ...availability.modules,
    userData: {
      status: 'unavailable',
      provider: 'plugin',
    },
  },
});
