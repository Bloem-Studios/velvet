import { pathToFileURL } from 'node:url';

// The image no longer ships npm, so it cannot download plugins at startup.
// Optional JS plugins are mounted under VELVET_PLUGINS_DIR instead, and
// first-party plugins run in Velvet Core.
const installerSettings = [
  'VELVET_PLUGIN_CATALOGS_JSON',
  'VELVET_PLUGIN_IDS',
  'PLUGIN_RELEASE_ASSETS',
  'PLUGIN_PACKAGES',
  'HOMELAB_PLUGIN_PACKAGES',
];

const isConfigured = (value) => {
  if (!value || !value.trim()) return false;
  try {
    const parsed = JSON.parse(value);
    return !Array.isArray(parsed) || parsed.length > 0;
  } catch {
    return true;
  }
};

export const startupInstallerSettings = (env = process.env) =>
  installerSettings.filter((name) => isConfigured(env[name]));

// A deployment that still configures the installer would otherwise start
// without the plugins it asked for.
export const assertNoStartupInstaller = (env = process.env) => {
  const configured = startupInstallerSettings(env);
  if (configured.length === 0) return;
  throw new Error(
    `${configured.join(', ')} configure the removed startup plugin installer. ` +
      'Mount plugin packages under VELVET_PLUGINS_DIR and list them in its manifest.json ' +
      'or VELVET_PLUGIN_SOURCES_JSON instead, then unset these variables.'
  );
};

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  assertNoStartupInstaller();
}
