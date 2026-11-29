// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { VELVET_PRODUCT_NAME, resolveBranding } from '../branding';

const LOGO_URL = '/branding/logo?v=0123456789abcdef';

describe('resolveBranding', () => {
  it('keeps stock Velvet branding when neither setting is present', () => {
    expect(
      resolveBranding({
        VITE_APP_NAME: 'Velvet',
        VITE_CUSTOM_APP_NAME: '',
        VITE_CUSTOM_LOGO_URL: '',
      })
    ).toEqual({ appName: 'Velvet', logoUrl: '', isCustom: false });
  });

  it('falls back to Velvet when no name is configured at all', () => {
    expect(resolveBranding({}).appName).toBe(VELVET_PRODUCT_NAME);
    expect(VELVET_PRODUCT_NAME).toBe('Velvet');
  });

  it('uses the custom app name and marks the deployment as custom', () => {
    expect(
      resolveBranding({ VITE_APP_NAME: 'Velvet', VITE_CUSTOM_APP_NAME: '  Example Media ' })
    ).toEqual({ appName: 'Example Media', logoUrl: '', isCustom: true });
  });

  it('treats a logo alone as custom branding', () => {
    expect(resolveBranding({ VITE_APP_NAME: 'Velvet', VITE_CUSTOM_LOGO_URL: LOGO_URL })).toEqual({
      appName: 'Velvet',
      logoUrl: LOGO_URL,
      isCustom: true,
    });
  });

  it('ignores a whitespace-only custom name', () => {
    expect(resolveBranding({ VITE_APP_NAME: 'Velvet', VITE_CUSTOM_APP_NAME: '   ' })).toEqual({
      appName: 'Velvet',
      logoUrl: '',
      isCustom: false,
    });
  });
});
