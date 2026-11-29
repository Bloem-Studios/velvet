import { describe, expect, it } from 'vitest';
import { buildRuntimeConfig } from '../runtime-config.js';

describe('server runtime config', () => {
  it('does not expose server plugin configuration or credentials', () => {
    const config = buildRuntimeConfig({
      VITE_ENABLE_PLUGINS: 'true',
      VELVET_PLUGINS_DIR: '/plugins',
      VELVET_PLUGIN_DATA_DIR: '/app/data/plugins',
      VITE_PLUGIN_SOURCES_JSON:
        '{"plugins":{"velvet-user-data":{"kind":"path","path":"/plugins/velvet-user-data/current","package":"@velvet-project/velvet-user-data","version":"0.1.4"}}}',
      PLUGIN_GIT_CREDENTIAL_HOMELAB_GIT_KEY_PATH: '/run/secrets/plugin_deploy_key',
      HOMELAB_PLUGIN_SSH_KEY: 'secret-key',
      GITHUB_PACKAGE_TOKEN: 'secret-token',
    });

    expect(config).not.toHaveProperty('VITE_ENABLE_PLUGINS');
    expect(config).not.toHaveProperty('VITE_PLUGINS_DIR');
    expect(config).not.toHaveProperty('VELVET_PLUGIN_DATA_DIR');
    expect(config).not.toHaveProperty('VITE_PLUGIN_SOURCES_JSON');
    expect(JSON.stringify(config)).not.toContain('secret-key');
    expect(JSON.stringify(config)).not.toContain('secret-token');
    expect(JSON.stringify(config)).not.toContain('/run/secrets/plugin_deploy_key');
  });

  it('publishes only a versioned gateway URL for a validated custom logo', () => {
    const config = buildRuntimeConfig(
      { VELVET_CUSTOM_LOGO: '/branding/customer-logo.svg' },
      { customLogo: { version: '0123456789abcdef' } }
    );

    expect(config.VITE_CUSTOM_LOGO_URL).toBe('/branding/logo?v=0123456789abcdef');
    expect(config).not.toHaveProperty('VELVET_CUSTOM_LOGO');
    expect(JSON.stringify(config)).not.toContain('customer-logo.svg');
  });

  it('publishes no logo URL when the custom logo is unset or was rejected', () => {
    expect(
      buildRuntimeConfig({ VELVET_CUSTOM_LOGO: '/branding/customer-logo.svg' }).VITE_CUSTOM_LOGO_URL
    ).toBe('');
    expect(buildRuntimeConfig({}, { customLogo: null }).VITE_CUSTOM_LOGO_URL).toBe('');
  });
});
