// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { assertNoStartupInstaller, startupInstallerSettings } from '../plugin-startup.mjs';

describe('retired startup plugin installer', () => {
  it('allows startup when no installer setting is configured', () => {
    expect(startupInstallerSettings({})).toEqual([]);
    expect(
      startupInstallerSettings({ VELVET_PLUGIN_CATALOGS_JSON: '[]', PLUGIN_PACKAGES: ' ' })
    ).toEqual([]);
    expect(() => assertNoStartupInstaller({})).not.toThrow();
  });

  it('names every configured installer setting', () => {
    const env = {
      VELVET_PLUGIN_CATALOGS_JSON: '["https://catalog.example.invalid/manifest.json"]',
      VELVET_PLUGIN_IDS: 'user-data',
      PLUGIN_RELEASE_ASSETS: '[{"id":"user-data"}]',
      HOMELAB_PLUGIN_PACKAGES: 'not json',
    };

    expect(startupInstallerSettings(env)).toEqual([
      'VELVET_PLUGIN_CATALOGS_JSON',
      'VELVET_PLUGIN_IDS',
      'PLUGIN_RELEASE_ASSETS',
      'HOMELAB_PLUGIN_PACKAGES',
    ]);
  });

  it('refuses to start rather than silently dropping configured plugins', () => {
    expect(() => assertNoStartupInstaller({ PLUGIN_PACKAGES: '[{"id":"x"}]' })).toThrow(
      /PLUGIN_PACKAGES.*mount/is
    );
  });
});
