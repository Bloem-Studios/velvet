import { CUSTOM_LOGO_ROUTE } from './custom-logo.js';

// `customLogo` is the result of loadCustomLogo(). Only its content-hash version reaches the
// browser; the configured file path (VELVET_CUSTOM_LOGO) is never published.
export function buildRuntimeConfig(
  env = process.env,
  { customLogo = null } = {}
) {
  return {
    // Core
    VITE_APP_NAME: env.VITE_APP_NAME || 'Velvet',
    VITE_CUSTOM_APP_NAME: env.VITE_CUSTOM_APP_NAME || '',
    VITE_CUSTOM_LOGO_URL: customLogo ? `${CUSTOM_LOGO_ROUTE}?v=${customLogo.version}` : '',
    // Auth
    VITE_OIDC_AUTHORITY: env.VITE_OIDC_AUTHORITY || 'https://auth.example.com',
    VITE_OIDC_CLIENT_ID: env.VITE_OIDC_CLIENT_ID || 'velvet',
    VITE_OIDC_AUTO_REDIRECT: env.VITE_OIDC_AUTO_REDIRECT || 'false',
    VITE_DISABLE_AUTH: env.VITE_DISABLE_AUTH || 'false',
    VITE_HIDE_LOGOUT_BUTTON: env.VITE_HIDE_LOGOUT_BUTTON === 'true',
    // Feature flags
    VITE_ENABLE_DOWNLOADS: env.VITE_ENABLE_DOWNLOADS === 'true',
    VITE_ENABLE_HELP: env.VITE_ENABLE_HELP === 'true',
    VITE_SAVE_ALL_TIMESTAMPS: env.VITE_SAVE_ALL_TIMESTAMPS === 'true',
    VITE_SHOW_VIDEO_LIST_COUNTS: env.VITE_SHOW_VIDEO_LIST_COUNTS === 'true',
  };
}
