import { beforeEach, describe, expect, it, vi } from 'vitest';

const LOGO_URL = '/branding/logo?v=0123456789abcdef';

describe('runtime custom logo URL', () => {
  beforeEach(() => {
    vi.resetModules();
    window.__velvetRuntimeConfig = undefined;
    window.__velvetRuntimeConfigPromise = undefined;
  });

  it('has no custom logo unless the gateway publishes one', async () => {
    const { configService } = await import('../runtime');

    expect(configService.getConfigSync().VITE_CUSTOM_LOGO_URL).toBe('');
  });

  it('accepts the versioned gateway logo route', async () => {
    window.__velvetRuntimeConfig = {
      VITE_CUSTOM_LOGO_URL: LOGO_URL,
    } as Window['__velvetRuntimeConfig'];

    const { configService } = await import('../runtime');
    await configService.preload();

    expect(configService.getConfigSync().VITE_CUSTOM_LOGO_URL).toBe(LOGO_URL);
  });

  it.each([
    'https://cdn.example.com/logo.png',
    '//cdn.example.com/branding/logo?v=0123456789abcdef',
    '/branding/logo',
    '/branding/logo?v=../../etc/passwd',
    '/velvet-logo.svg',
  ])('rejects %s', async (value) => {
    window.__velvetRuntimeConfig = {
      VITE_CUSTOM_LOGO_URL: value,
    } as Window['__velvetRuntimeConfig'];

    const { configService } = await import('../runtime');
    await configService.preload();

    expect(configService.getConfigSync().VITE_CUSTOM_LOGO_URL).toBe('');
  });
});
