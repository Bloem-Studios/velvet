import type { RuntimeConfig } from './runtime';

// The product name. It is never translated and is never replaced by custom branding in the
// "Powered by" line.
export const VELVET_PRODUCT_NAME = 'Velvet';

export interface Branding {
  appName: string;
  logoUrl: string;
  isCustom: boolean;
}

type BrandingSource = Partial<
  Pick<RuntimeConfig, 'VITE_APP_NAME' | 'VITE_CUSTOM_APP_NAME' | 'VITE_CUSTOM_LOGO_URL'>
>;

export const resolveBranding = (config: BrandingSource): Branding => {
  const customName = (config.VITE_CUSTOM_APP_NAME ?? '').trim();
  const logoUrl = config.VITE_CUSTOM_LOGO_URL ?? '';

  return {
    appName: customName || config.VITE_APP_NAME || VELVET_PRODUCT_NAME,
    logoUrl,
    isCustom: customName !== '' || logoUrl !== '',
  };
};
