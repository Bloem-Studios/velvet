import { readFile as readFileFromDisk, realpath as realpathFromDisk } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const FAILED_PLUGIN_ERROR = {
  code: 'PLUGIN_LOAD_FAILED',
  message: 'Plugin could not be loaded',
};

const FAILED_ACTIVATION_ERROR = {
  code: 'PLUGIN_ACTIVATION_FAILED',
  message: 'Plugin could not be activated',
};

const parseEnabled = (value) => value === true || value === 'true';
const isSafePluginId = (value) => /^[a-z0-9][a-z0-9._-]*$/i.test(value);

const parseSources = (json) => {
  if (!json) return {};

  try {
    const parsed = JSON.parse(json);
    return parsed &&
      typeof parsed === 'object' &&
      parsed.plugins &&
      typeof parsed.plugins === 'object'
      ? parsed.plugins
      : {};
  } catch {
    return {};
  }
};

const loadSources = async (env, readFile) => {
  const configuredSources = parseSources(
    env.VELVET_PLUGIN_SOURCES_JSON || env.VITE_PLUGIN_SOURCES_JSON
  );
  if (Object.keys(configuredSources).length > 0) return configuredSources;

  const pluginsDir = env.VELVET_PLUGINS_DIR || env.VITE_PLUGINS_DIR || '';
  if (pluginsDir) {
    try {
      const manifest = await readFile(path.join(pluginsDir, 'manifest.json'), 'utf8');
      const mountedSources = parseSources(manifest);
      if (Object.keys(mountedSources).length > 0) return mountedSources;
    } catch {
      // An absent mounted manifest is handled by the built-in fallback below.
    }
  }

  if (env.USER_DATA_PLUGIN_MODULE && env.USER_DATA_PLUGIN_ENABLED !== 'false') {
    return {
      userData: {
        kind: 'module',
        specifier: env.USER_DATA_PLUGIN_MODULE,
      },
    };
  }

  return {};
};

const getServerExport = (packageManifest) => {
  const serverExport = packageManifest.exports?.['./server'];
  if (typeof serverExport === 'string') return serverExport;
  if (serverExport && typeof serverExport === 'object') {
    return serverExport.import || serverExport.default || null;
  }
  return null;
};

const assertMountedPath = (pluginPath, pluginsDir) => {
  const resolvedPath = path.resolve(pluginPath);
  const resolvedRoot = path.resolve(pluginsDir);
  const relativePath = path.relative(resolvedRoot, resolvedPath);

  if (relativePath.startsWith('..') || path.isAbsolute(relativePath)) {
    throw new Error('Plugin path is outside the configured plugin directory');
  }

  return resolvedPath;
};

const resolvePathSource = async ({ source, pluginsDir, readFile }) => {
  if (!source.path || !pluginsDir) {
    throw new Error('Mounted plugin paths require a configured plugin directory');
  }

  const pluginPath = assertMountedPath(
    path.isAbsolute(source.path) ? source.path : path.join(pluginsDir, source.path),
    pluginsDir
  );
  if (/\.(?:cjs|mjs|js)$/.test(pluginPath)) {
    return {
      importSpecifier: pathToFileURL(pluginPath).href,
      rootPath: path.dirname(pluginPath),
    };
  }

  const packageManifest = JSON.parse(await readFile(path.join(pluginPath, 'package.json'), 'utf8'));
  const serverExport = getServerExport(packageManifest);
  if (!serverExport || typeof serverExport !== 'string') {
    throw new Error('Plugin package does not expose a server entry');
  }

  const serverEntry = path.resolve(pluginPath, serverExport);
  assertMountedPath(serverEntry, pluginPath);

  return {
    importSpecifier: pathToFileURL(serverEntry).href,
    rootPath: pluginPath,
    name: packageManifest.name,
    version: packageManifest.version,
  };
};

const resolveSource = async ({ source, pluginsDir, readFile, resolveModule }) => {
  if (!source || typeof source !== 'object') {
    throw new Error('Plugin source is invalid');
  }

  if (source.kind === 'path') {
    return resolvePathSource({ source, pluginsDir, readFile });
  }

  if (source.kind === 'package' && typeof source.name === 'string' && source.name.trim()) {
    const packageManifestUrl = await Promise.resolve(resolveModule(`${source.name}/package.json`));
    return {
      importSpecifier: `${source.name}/server`,
      rootPath: path.dirname(fileURLToPath(packageManifestUrl)),
      name: source.name,
      version: source.version,
    };
  }

  if (source.kind === 'module' && typeof source.specifier === 'string' && source.specifier.trim()) {
    const importSpecifier = source.specifier.startsWith('/')
      ? pathToFileURL(source.specifier).href
      : await Promise.resolve(resolveModule(source.specifier));
    return {
      importSpecifier,
      rootPath: path.dirname(fileURLToPath(importSpecifier)),
    };
  }

  if (source.kind === 'git') {
    throw new Error('Git plugin sources must be prepared before startup');
  }

  throw new Error('Plugin source kind is unsupported');
};

const userDataPluginAvailability = (status) => ({
  status,
  provider: 'plugin',
});

const resolveClientEntryPath = async (entry, pluginRoot, realpathPath) => {
  const entryUrl = entry instanceof URL ? entry : new URL(entry);
  if (entryUrl.protocol !== 'file:') {
    throw new Error('Plugin client entry must use a file URL');
  }

  const entryPath = fileURLToPath(entryUrl);
  const [canonicalEntryPath, canonicalPluginRoot] = await Promise.all([
    realpathPath(entryPath),
    realpathPath(pluginRoot),
  ]);
  return assertMountedPath(canonicalEntryPath, canonicalPluginRoot);
};

export async function loadPluginRuntime({
  env = process.env,
  importModule = (specifier) => import(specifier),
  readFile = readFileFromDisk,
  realpathPath = realpathFromDisk,
  resolveModule = (specifier) => import.meta.resolve(specifier),
} = {}) {
  const hasLegacyPlugin =
    Boolean(env.USER_DATA_PLUGIN_MODULE) && env.USER_DATA_PLUGIN_ENABLED !== 'false';
  const enabled =
    parseEnabled(env.VELVET_ENABLE_PLUGINS) ||
    parseEnabled(env.VITE_ENABLE_PLUGINS) ||
    hasLegacyPlugin;
  if (!enabled) {
    return {
      userData: null,
      availability: {
        enabled: false,
        state: 'disabled',
        plugins: [],
        modules: { userData: userDataPluginAvailability('disabled') },
      },
    };
  }

  const sources = await loadSources(env, readFile);
  const plugins = [];
  let userData = null;

  for (const [id, source] of Object.entries(sources)) {
    if (!isSafePluginId(id)) {
      plugins.push({
        id: 'invalid-plugin',
        name: 'invalid-plugin',
        status: 'unavailable',
        modules: [],
        error: FAILED_PLUGIN_ERROR,
      });
      continue;
    }

    try {
      const resolved = await resolveSource({
        source,
        pluginsDir: env.VELVET_PLUGINS_DIR || env.VITE_PLUGINS_DIR || '',
        readFile,
        resolveModule,
      });
      const pluginModule = await importModule(resolved.importSpecifier);
      const modules = [];

      if (typeof pluginModule.registerUserDataRoutes === 'function') {
        if (userData) throw new Error('Only one user-data provider may be active');
        const clientEntryPath = await resolveClientEntryPath(
          pluginModule.userDataClientEntry,
          resolved.rootPath,
          realpathPath
        );
        modules.push('user-data');
        userData = {
          pluginId: id,
          registerRoutes: pluginModule.registerUserDataRoutes,
          clientEntryPath,
        };
      }

      if (modules.length === 0) {
        throw new Error('Plugin does not contribute a supported module');
      }

      plugins.push({
        id,
        name: resolved.name || id,
        ...(resolved.version ? { version: resolved.version } : {}),
        status: 'active',
        modules,
      });
    } catch {
      plugins.push({
        id,
        name: id,
        status: 'unavailable',
        modules: [],
        error: FAILED_PLUGIN_ERROR,
      });
    }
  }

  const hasFailures = plugins.some((plugin) => plugin.status === 'unavailable');
  const state = hasFailures || plugins.length === 0 ? 'degraded' : 'active';

  return {
    userData,
    availability: {
      enabled: true,
      state,
      plugins,
      modules: {
        userData: userData
          ? {
              status: 'active',
              provider: 'plugin',
              pluginId: userData.pluginId,
              clientEntry: `/api/plugins/${encodeURIComponent(userData.pluginId)}/client.js`,
            }
          : userDataPluginAvailability('unavailable'),
      },
    },
  };
}

export function getPluginClientEntryPath(runtime, pluginId) {
  if (
    runtime.userData?.pluginId !== pluginId ||
    runtime.availability.modules.userData.status !== 'active'
  ) {
    return null;
  }

  return runtime.userData.clientEntryPath;
}

export async function registerUserDataPluginRoutes(runtime, hostOptions) {
  if (!runtime.userData?.registerRoutes) return null;

  const pluginId = runtime.userData.pluginId;
  try {
    return await Promise.resolve(runtime.userData.registerRoutes(hostOptions));
  } catch {
    runtime.userData = null;
    runtime.availability.state = 'degraded';
    runtime.availability.modules.userData = userDataPluginAvailability('unavailable');

    const plugin = runtime.availability.plugins.find((entry) => entry.id === pluginId);
    if (plugin) {
      plugin.status = 'unavailable';
      plugin.modules = [];
      plugin.error = FAILED_ACTIVATION_ERROR;
    }

    return null;
  }
}
