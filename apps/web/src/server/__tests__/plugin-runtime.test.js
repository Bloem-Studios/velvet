import { mkdir, mkdtemp, realpath, symlink, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

import { describe, expect, it, vi } from 'vitest';

import {
  getPluginClientEntryPath,
  loadPluginRuntime,
  registerUserDataPluginRoutes,
} from '../plugin-runtime.js';

const preserveVirtualPath = async (filePath) => filePath;
const loadVirtualPluginRuntime = (options) =>
  loadPluginRuntime({ ...options, realpathPath: preserveVirtualPath });

describe('server plugin runtime', () => {
  it('loads a mounted user-data plugin and exposes sanitized availability', async () => {
    const registerUserDataRoutes = vi.fn();
    const importModule = vi.fn(async () => ({
      registerUserDataRoutes,
      userDataClientEntry: 'file:///plugins/user-data/dist/client/index.js',
    }));
    const readFile = vi.fn(async (filePath) => {
      expect(filePath).toBe('/plugins/user-data/package.json');
      return JSON.stringify({
        name: '@example/velvet-user-data',
        version: '1.2.3',
        exports: {
          './server': {
            import: './src/server/index.js',
          },
        },
      });
    });

    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VITE_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            userData: { kind: 'path', path: '/plugins/user-data' },
          },
        }),
      },
      importModule,
      readFile,
    });

    expect(runtime.userData?.registerRoutes).toBe(registerUserDataRoutes);
    expect(getPluginClientEntryPath(runtime, 'userData')).toBe(
      '/plugins/user-data/dist/client/index.js'
    );
    expect(runtime.availability).toEqual({
      enabled: true,
      state: 'active',
      plugins: [
        {
          id: 'userData',
          name: '@example/velvet-user-data',
          version: '1.2.3',
          status: 'active',
          modules: ['user-data'],
        },
      ],
      modules: {
        userData: {
          status: 'active',
          provider: 'plugin',
          pluginId: 'userData',
          clientEntry: '/api/plugins/userData/client.js',
        },
      },
    });
    expect(JSON.stringify(runtime.availability)).not.toContain('file:');
    expect(JSON.stringify(runtime.availability)).not.toContain('/plugins/user-data');
  });

  it('accepts browser entries resolved through the installed current symlink', async () => {
    const pluginsDir = await mkdtemp(path.join(os.tmpdir(), 'velvet-plugin-runtime-'));
    const installDir = path.join(pluginsDir, 'user-data');
    const packageRoot = path.join(installDir, 'node_modules', '@example', 'velvet-user-data');
    await mkdir(path.join(packageRoot, 'dist', 'client'), { recursive: true });
    await mkdir(path.join(packageRoot, 'src', 'server'), { recursive: true });
    await writeFile(path.join(packageRoot, 'dist', 'client', 'index.js'), '');
    await writeFile(
      path.join(packageRoot, 'package.json'),
      JSON.stringify({
        name: '@example/velvet-user-data',
        version: '1.2.3',
        exports: { './server': { import: './src/server/index.js' } },
      })
    );
    const currentPath = path.join(installDir, 'current');
    await symlink(path.join('node_modules', '@example', 'velvet-user-data'), currentPath);
    const canonicalPackageRoot = await realpath(currentPath);
    const clientEntryPath = path.join(canonicalPackageRoot, 'dist', 'client', 'index.js');

    const runtime = await loadPluginRuntime({
      env: {
        VELVET_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: pluginsDir,
        VELVET_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: { userData: { kind: 'path', path: currentPath } },
        }),
      },
      importModule: vi.fn(async () => ({
        registerUserDataRoutes: vi.fn(),
        userDataClientEntry: pathToFileURL(clientEntryPath),
      })),
    });

    expect(runtime.availability.state).toBe('active');
    expect(getPluginClientEntryPath(runtime, 'userData')).toBe(clientEntryPath);
  });

  it('rejects a plugin whose browser entry does not exist', async () => {
    const pluginRoot = await mkdtemp(path.join(os.tmpdir(), 'velvet-missing-plugin-client-'));
    const runtime = await loadPluginRuntime({
      env: {
        USER_DATA_PLUGIN_MODULE: path.join(pluginRoot, 'server.js'),
      },
      importModule: vi.fn(async () => ({
        registerUserDataRoutes: vi.fn(),
        userDataClientEntry: pathToFileURL(path.join(pluginRoot, 'missing-client.js')),
      })),
    });

    expect(runtime.userData).toBeNull();
    expect(runtime.availability.state).toBe('degraded');
    expect(runtime.availability.plugins[0]).toMatchObject({
      id: 'userData',
      status: 'unavailable',
      modules: [],
    });
  });

  it('reports disabled plugins without a core user-data provider', async () => {
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'false',
        VITE_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            userData: { kind: 'path', path: '/plugins/user-data' },
          },
        }),
      },
      importModule: vi.fn(),
      readFile: vi.fn(),
    });

    expect(runtime.userData).toBeNull();
    expect(runtime.availability).toEqual({
      enabled: false,
      state: 'disabled',
      plugins: [],
      modules: {
        userData: {
          status: 'disabled',
          provider: 'plugin',
        },
      },
    });
  });

  it('sanitizes plugin failures without restoring a core provider', async () => {
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VITE_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            userData: { kind: 'path', path: '/plugins/user-data' },
          },
        }),
      },
      readFile: vi.fn(async () => {
        throw new Error('ENOENT: /plugins/user-data/package.json includes secret-token');
      }),
    });

    expect(runtime.userData).toBeNull();
    expect(runtime.availability).toEqual({
      enabled: true,
      state: 'degraded',
      plugins: [
        {
          id: 'userData',
          name: 'userData',
          status: 'unavailable',
          modules: [],
          error: {
            code: 'PLUGIN_LOAD_FAILED',
            message: 'Plugin could not be loaded',
          },
        },
      ],
      modules: {
        userData: {
          status: 'unavailable',
          provider: 'plugin',
        },
      },
    });
    expect(JSON.stringify(runtime.availability)).not.toContain('/plugins');
    expect(JSON.stringify(runtime.availability)).not.toContain('secret-token');
  });

  it('marks a loaded plugin degraded when its user-data routes cannot register', async () => {
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VITE_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            userData: { kind: 'path', path: '/plugins/user-data/server.js' },
          },
        }),
      },
      importModule: vi.fn(async () => ({
        registerUserDataRoutes: () => {
          throw new Error('database password secret-token was rejected');
        },
        userDataClientEntry: 'file:///plugins/user-data/dist/client/index.js',
      })),
    });

    await expect(registerUserDataPluginRoutes(runtime, {})).resolves.toBeNull();
    expect(runtime.availability.state).toBe('degraded');
    expect(runtime.availability.plugins[0]).toMatchObject({
      id: 'userData',
      status: 'unavailable',
      error: {
        code: 'PLUGIN_ACTIVATION_FAILED',
        message: 'Plugin could not be activated',
      },
    });
    expect(runtime.availability.modules.userData).toEqual({
      status: 'unavailable',
      provider: 'plugin',
    });
    expect(JSON.stringify(runtime.availability)).not.toContain('secret-token');
  });

  it('registers plugin-owned user-data routes without a host fallback', async () => {
    const registerUserDataRoutes = vi.fn(() => ({ isEnabled: true }));
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VITE_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: { userData: { kind: 'path', path: '/plugins/user-data/server.js' } },
        }),
      },
      importModule: vi.fn(async () => ({
        createUserDataPersistence: vi.fn(),
        registerUserDataRoutes,
        userDataClientEntry: 'file:///plugins/user-data/dist/client/index.js',
      })),
    });

    const hostOptions = { app: {}, requireAuth: vi.fn(), getAuthUserId: vi.fn() };
    await expect(registerUserDataPluginRoutes(runtime, hostOptions)).resolves.toEqual({
      isEnabled: true,
    });
    expect(registerUserDataRoutes).toHaveBeenCalledWith(hostOptions);
  });

  it('discovers the prep-service manifest and resolves relative mounted paths', async () => {
    const registerUserDataRoutes = vi.fn();
    const readFile = vi.fn(async (filePath) => {
      if (filePath === '/plugins/manifest.json') {
        return JSON.stringify({
          plugins: {
            userData: { kind: 'path', path: 'user-data/current' },
          },
        });
      }

      if (filePath === '/plugins/user-data/current/package.json') {
        return JSON.stringify({
          name: '@example/user-data',
          version: '2.0.0',
          exports: { './server': './server/index.js' },
        });
      }

      throw new Error(`Unexpected read: ${filePath}`);
    });

    const runtime = await loadVirtualPluginRuntime({
      env: {
        VITE_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
      },
      readFile,
      importModule: vi.fn(async () => ({
        registerUserDataRoutes,
        userDataClientEntry: 'file:///plugins/user-data/current/dist/client/index.js',
      })),
    });

    expect(runtime.userData?.registerRoutes).toBe(registerUserDataRoutes);
    expect(runtime.availability.plugins[0]).toMatchObject({
      id: 'userData',
      status: 'active',
      version: '2.0.0',
    });
  });

  it('accepts the legacy explicit user-data module as a migration input', async () => {
    const registerUserDataRoutes = vi.fn();
    const importModule = vi.fn(async () => ({
      registerUserDataRoutes,
      userDataClientEntry: 'file:///opt/legacy-user-data/client.js',
    }));

    const runtime = await loadVirtualPluginRuntime({
      env: {
        USER_DATA_PLUGIN_MODULE: '/opt/legacy-user-data/server.js',
      },
      importModule,
    });

    expect(runtime.availability.enabled).toBe(true);
    expect(runtime.availability.state).toBe('active');
    expect(runtime.userData?.registerRoutes).toBe(registerUserDataRoutes);
    expect(importModule).toHaveBeenCalledWith('file:///opt/legacy-user-data/server.js');
  });

  it('rejects plugin ids that cannot safely own a data directory', async () => {
    const importModule = vi.fn();
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VELVET_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VELVET_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            '../../escape': { kind: 'path', path: '/plugins/user-data/server.js' },
          },
        }),
      },
      importModule,
    });

    expect(importModule).not.toHaveBeenCalled();
    expect(runtime.availability.state).toBe('degraded');
    expect(runtime.availability.plugins).toEqual([
      {
        id: 'invalid-plugin',
        name: 'invalid-plugin',
        status: 'unavailable',
        modules: [],
        error: {
          code: 'PLUGIN_LOAD_FAILED',
          message: 'Plugin could not be loaded',
        },
      },
    ]);
  });

  it('rejects browser entries outside the approved plugin root', async () => {
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VELVET_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VELVET_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: { userData: { kind: 'path', path: '/plugins/user-data/server.js' } },
        }),
      },
      importModule: vi.fn(async () => ({
        registerUserDataRoutes: vi.fn(),
        userDataClientEntry: 'file:///etc/passwd',
      })),
    });

    expect(runtime.userData).toBeNull();
    expect(runtime.availability.plugins[0]).toMatchObject({
      id: 'userData',
      status: 'unavailable',
      modules: [],
    });
  });

  it('reports additional user-data providers as unavailable conflicts', async () => {
    const runtime = await loadVirtualPluginRuntime({
      env: {
        VELVET_ENABLE_PLUGINS: 'true',
        VELVET_PLUGINS_DIR: '/plugins',
        VELVET_PLUGIN_SOURCES_JSON: JSON.stringify({
          plugins: {
            primary: { kind: 'path', path: '/plugins/primary/server.js' },
            conflicting: { kind: 'path', path: '/plugins/conflicting/server.js' },
          },
        }),
      },
      importModule: vi.fn(async (specifier) => ({
        registerUserDataRoutes: vi.fn(),
        userDataClientEntry: specifier.replace('/server.js', '/client.js'),
      })),
    });

    expect(runtime.userData?.pluginId).toBe('primary');
    expect(runtime.availability.state).toBe('degraded');
    expect(runtime.availability.plugins[1]).toMatchObject({
      id: 'conflicting',
      status: 'unavailable',
      modules: [],
    });
  });
});
