import { beforeEach, describe, expect, it, vi } from 'vitest';

describe('runtime help flag', () => {
  beforeEach(() => {
    vi.resetModules();
    window.__velvetRuntimeConfig = undefined;
    window.__velvetRuntimeConfigPromise = undefined;
  });

  it('keeps help disabled unless VITE_ENABLE_HELP is explicitly true', async () => {
    const { configService } = await import('../runtime');

    expect(configService.getConfigSync().VITE_ENABLE_HELP).toBe(false);
  });

  it('reads VITE_ENABLE_HELP from the runtime config payload', async () => {
    window.__velvetRuntimeConfig = {
      VITE_ENABLE_HELP: true,
    } as Window['__velvetRuntimeConfig'];

    const { configService } = await import('../runtime');

    await configService.preload();

    expect(configService.getConfigSync().VITE_ENABLE_HELP).toBe(true);
  });

  it('ignores server-only plugin locations in the runtime config payload', async () => {
    window.__velvetRuntimeConfig = {
      VELVET_PLUGIN_DATA_DIR: '/app/data/plugins',
      VITE_PLUGIN_SOURCES_JSON:
        '{"plugins":{"userData":{"kind":"path","path":"/plugins/user-data-plugin"}}}',
    } as Window['__velvetRuntimeConfig'];

    const { configService } = await import('../runtime');

    await configService.preload();

    expect(configService.getConfigSync()).not.toHaveProperty('VITE_PLUGIN_SOURCES_JSON');
    expect(configService.getConfigSync()).not.toHaveProperty('VELVET_PLUGIN_DATA_DIR');
  });
});
