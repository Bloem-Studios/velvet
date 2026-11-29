import { describe, expect, it } from 'vitest';
import { configService } from '../runtime';

describe('runtime config defaults', () => {
  it('keeps download UI disabled unless VITE_ENABLE_DOWNLOADS is explicitly true', () => {
    expect(configService.getConfigSync().VITE_ENABLE_DOWNLOADS).toBe(false);
  });

  it('does not expose a separate backend download flag to the browser runtime config', () => {
    expect(configService.getConfigSync()).not.toHaveProperty('ENABLE_VIDEO_DOWNLOAD');
  });

  it('does not expose server plugin locations to the browser runtime config', () => {
    expect(configService.getConfigSync()).not.toHaveProperty('VITE_PLUGIN_SOURCES_JSON');
    expect(configService.getConfigSync()).not.toHaveProperty('VELVET_PLUGIN_DATA_DIR');
  });
});
